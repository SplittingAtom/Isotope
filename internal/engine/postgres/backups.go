package postgres

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/objectstore"
	"github.com/splittingatom/isotope/internal/project"
)

const (
	// backupPlugin is the Barman Cloud plugin of CloudNativePG.
	backupPlugin = "barman-cloud.cloudnative-pg.io"
	// keepMarker and keepAlone are Barman's own way to exempt a backup from retention: an object
	// beside the backup. "standalone" keeps the logs that this backup needs, and no more. Barman
	// takes anything else, a newline at the end included, to mean every log since.
	keepMarker = "annotations/keep"
	keepAlone  = "standalone"
	// backupHours is how many hours from midnight UTC the daily backups are spread over.
	backupHours = 6
	// walName is the length of the name of one piece of the log.
	walName = 24
)

// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=backups;scheduledbackups,verbs=get;list;watch;create;patch
// +kubebuilder:rbac:groups=barmancloud.cnpg.io,resources=objectstores,verbs=create;patch

// serverName is the folder of one database in the store. It holds part of the database's UID,
// so that a later database of the same name never writes into the backups of an earlier one, and
// the major version, because the logs of one lead nowhere in the backups of another.
func serverName(db *v1alpha1.Database) string {
	return db.Name + "-" + string(db.UID)[:min(8, len(db.UID))] + "-" + majorOf(db)
}

// backupPath is that folder with everything above it, as a path in the bucket.
func backupPath(db *v1alpha1.Database, store engine.Store) string {
	return objectstore.Path(store.Spec.Prefix, store.Project, serverName(db))
}

// backupPlugins has every instance archive its logs. No setting leaves it out (R-BKP-1).
func backupPlugins(db *v1alpha1.Database) []cnpgv1.PluginConfiguration {
	archives := true
	return []cnpgv1.PluginConfiguration{{Name: backupPlugin, IsWALArchiver: &archives,
		Parameters: map[string]string{"barmanObjectName": db.Name, "serverName": serverName(db)}}}
}

// archive is the plugin's own description of where the backups of a database go and how long
// they stay.
func archive(db *v1alpha1.Database, store engine.Store) *unstructured.Unstructured {
	key := func(name string) map[string]any { return map[string]any{"name": project.StoreSecret, "key": name} }
	credentials := map[string]any{"accessKeyId": key(objectstore.SecretKeyID), "secretAccessKey": key(objectstore.SecretAccess)}
	if store.Spec.Region != "" {
		credentials["region"] = key(objectstore.SecretRegion)
	}
	configuration := map[string]any{
		"destinationPath": "s3://" + objectstore.Path(store.Spec.Bucket, store.Spec.Prefix, store.Project) + "/",
		"s3Credentials":   credentials,
		"wal":             map[string]any{"compression": "gzip"},
		"data":            map[string]any{"compression": "gzip"},
	}
	if store.Spec.EndpointURL != "" {
		configuration["endpointURL"] = store.Spec.EndpointURL
	}
	// Requests only: the project's quota refuses a pod that has a container without them. A
	// limit would slow archiving down, or end the backup of a large database.
	requests := map[string]any{"cpu": project.BackupCPU, "memory": project.BackupMemory}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "barmancloud.cnpg.io/v1", "kind": "ObjectStore",
		"metadata": map[string]any{"name": db.Name, "namespace": db.Namespace},
		"spec": map[string]any{
			"retentionPolicy":              fmt.Sprintf("%dd", max(db.Spec.Backup.RetentionDays, 1)),
			"configuration":                configuration,
			"instanceSidecarConfiguration": map[string]any{"resources": map[string]any{"requests": requests}},
		},
	}}
}

// daily takes a backup at once and then every night, each database at its own time.
func daily(db *v1alpha1.Database) *cnpgv1.ScheduledBackup {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(db.UID))
	minute, now := hash.Sum32()%(backupHours*60), true
	return &cnpgv1.ScheduledBackup{
		ObjectMeta: metav1.ObjectMeta{Name: db.Name, Namespace: db.Namespace},
		Spec: cnpgv1.ScheduledBackupSpec{
			Schedule:  fmt.Sprintf("0 %d %d * * *", minute%60, minute/60), // Seconds come first.
			Immediate: &now, Cluster: cnpgv1.LocalObjectReference{Name: db.Name}, BackupOwnerReference: "cluster",
			Method: cnpgv1.BackupMethodPlugin, PluginConfiguration: &cnpgv1.BackupPluginConfiguration{Name: backupPlugin},
		},
	}
}

// first sees that a running database gets a base backup to restore from. The schedule takes one at
// once, and after a failure, such as a stop in the middle of it, only the next night.
func first(ctx context.Context, c client.Client, db *v1alpha1.Database, cluster *cnpgv1.Cluster) error {
	var backups cnpgv1.BackupList
	if err := c.List(ctx, &backups, client.InNamespace(db.Namespace)); err != nil {
		return err
	}
	since := folderSince(cluster)
	var failed int
	var last time.Time
	for i := range backups.Items {
		b := &backups.Items[i]
		if !ordinary(db, b) || !inFolder(db, b, since) {
			continue
		}
		if b.Status.Phase != cnpgv1.BackupPhaseFailed {
			return nil // It is there, or being taken.
		}
		failed++
		if b.CreationTimestamp.After(last) {
			last = b.CreationTimestamp.Time
		}
	}
	now, named := time.Now(), db.Name
	if !since.IsZero() {
		named += "-" + majorOf(db)
	}
	if now.Before(last.Add(patience(failed))) {
		return nil
	}
	return own(ctx, c, db, db.Name, &cnpgv1.Backup{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("%s-first-%d", named, failed+1), Namespace: db.Namespace}, Spec: cnpgv1.BackupSpec{
		Cluster: cnpgv1.LocalObjectReference{Name: db.Name}, Method: cnpgv1.BackupMethodPlugin,
		PluginConfiguration: &cnpgv1.BackupPluginConfiguration{Name: backupPlugin},
	}})
}

// patience is how long to wait after a number of failures: half a minute, and twice as long each
// time, up to an hour.
func patience(failed int) time.Duration {
	if failed == 0 {
		return 0
	}
	return min(30*time.Second<<min(failed-1, 10), time.Hour)
}

// ordinary says whether a backup is one of this database that retention looks after. An earlier
// database may have had its name. A named backup can be the only one left from its time, without
// the logs that lead on from it.
func ordinary(db *v1alpha1.Database, b *cnpgv1.Backup) bool {
	owner := metav1.GetControllerOf(b)
	return b.Spec.Cluster.Name == db.Name && !b.CreationTimestamp.Before(&db.CreationTimestamp) && (owner == nil || owner.Kind != "Backup")
}

// recovery says how well a running database is backed up, or nil when the store does not say.
func recovery(ctx context.Context, c client.Client, db *v1alpha1.Database, cluster *cnpgv1.Cluster, store engine.Store) (*v1alpha1.RecoveryStatus, error) {
	var backups cnpgv1.BackupList
	if err := c.List(ctx, &backups, client.InNamespace(db.Namespace)); err != nil {
		return nil, err
	}
	r, since := &v1alpha1.RecoveryStatus{}, folderSince(cluster)
	for i := range backups.Items {
		b := &backups.Items[i]
		done := b.Status.StoppedAt
		// An earlier database may have had this name, and its named backups are still there.
		if b.Spec.Cluster.Name != db.Name || b.Status.Phase != cnpgv1.BackupPhaseCompleted || done == nil || b.CreationTimestamp.Before(&db.CreationTimestamp) || !inFolder(db, b, since) {
			continue
		}
		if r.LastBackupAt == nil || r.LastBackupAt.Before(done) {
			r.LastBackupAt = done.DeepCopy()
		}
		// A named backup is no start of the window.
		if ordinary(db, b) && (r.EarliestPoint == nil || done.Before(r.EarliestPoint)) {
			r.EarliestPoint = done.DeepCopy()
		}
	}
	// Barman keeps the last backup from before the window, to be able to reach its start. Whole
	// hours, so that the status does not change with every look.
	window := metav1.NewTime(time.Now().AddDate(0, 0, -int(db.Spec.Backup.RetentionDays)).Truncate(time.Hour).Add(time.Hour))
	if r.EarliestPoint != nil && r.EarliestPoint.Before(&window) {
		r.EarliestPoint = &window
	}

	logs := backupPath(db, store) + "/wals/"
	folders, err := store.Contents.Folders(ctx, logs)
	if err != nil || len(folders) == 0 {
		// A store that does not answer is reported on the ObjectStore. The database runs on.
		return nil, nil //nolint:nilerr // Explained above.
	}
	objects, err := store.Contents.List(ctx, logs+slices.Max(folders)+"/")
	if err != nil {
		return nil, nil //nolint:nilerr // Explained above.
	}
	for _, o := range objects {
		name, _, _ := strings.Cut(o.Key[strings.LastIndex(o.Key, "/")+1:], ".")
		if len(name) == walName && name > r.LastArchivedPosition {
			latest := metav1.NewTime(o.Modified.Truncate(time.Second))
			r.LastArchivedPosition, r.LatestPoint = name, &latest
		}
	}
	if at := marked(cluster); at != nil {
		r.LatestPoint = at
	}
	return r, nil
}

// unarchived is how long the log may fail to reach the store before it is worth a word. Postgres
// tries again by itself.
const unarchived = time.Minute

// archiveFails says whether the log has not reached the store for a while. A backup that is taken
// meanwhile does not fail: it waits for its log, for as long as that takes.
func archiveFails(cluster *cnpgv1.Cluster, now time.Time) bool {
	archiving := meta.FindStatusCondition(cluster.Status.Conditions, string(cnpgv1.ConditionContinuousArchiving))
	return archiving != nil && archiving.Status == metav1.ConditionFalse && now.Sub(archiving.LastTransitionTime.Time) > unarchived
}

// backupsOf says whether the backups of a database work. What the operator says of a failure can
// hold output of the tools it ran, and is not repeated.
func backupsOf(ctx context.Context, c client.Client, db *v1alpha1.Database, cluster *cnpgv1.Cluster, now time.Time) (*engine.Backups, error) {
	if archiveFails(cluster, now) {
		return &engine.Backups{Reason: "ArchiveFailing", Message: "The object store does not take the log of this database. What is written now cannot be restored, no backup completes, and the storage fills. Check the object store and its keys; the rest follows by itself."}, nil
	}
	var backups cnpgv1.BackupList
	if err := c.List(ctx, &backups, client.InNamespace(db.Namespace)); err != nil {
		return nil, err
	}
	// Of two in the same second, the one that failed counts.
	later := func(b, than *cnpgv1.Backup) bool {
		if b.CreationTimestamp.Equal(&than.CreationTimestamp) {
			return b.Status.Phase == cnpgv1.BackupPhaseFailed
		}
		return than.CreationTimestamp.Before(&b.CreationTimestamp)
	}
	var last *cnpgv1.Backup
	for i := range backups.Items {
		b := &backups.Items[i]
		over := b.Status.Phase == cnpgv1.BackupPhaseCompleted || b.Status.Phase == cnpgv1.BackupPhaseFailed
		if over && b.Spec.Cluster.Name == db.Name && !b.CreationTimestamp.Before(&db.CreationTimestamp) && (last == nil || later(b, last)) {
			last = b
		}
	}
	if last != nil && last.Status.Phase == cnpgv1.BackupPhaseFailed {
		return &engine.Backups{Reason: "BackupFailed", Message: "The last backup failed. Earlier ones are still there. Check the object store, and take a backup by hand to see whether it works again."}, nil
	}
	return &engine.Backups{}, nil
}

func (postgres) Backup(ctx context.Context, c client.Client, db *v1alpha1.Database, b *v1alpha1.Backup, store engine.Store) (engine.ObservedBackup, error) {
	pending := func(reason, message string) (engine.ObservedBackup, error) {
		return engine.ObservedBackup{Phase: v1alpha1.PhasePending, Reason: reason, Message: message}, nil
	}
	// The daily backups have names of their own in this namespace, which start with the database's.
	key := client.ObjectKey{Namespace: b.Namespace, Name: "named." + b.Name}
	var taken cnpgv1.Backup
	if err := c.Get(ctx, key, &taken); client.IgnoreNotFound(err) != nil {
		return engine.ObservedBackup{}, err
	} else if err != nil {
		if db.Spec.State == v1alpha1.StateStopped {
			return pending("DatabaseStopped", fmt.Sprintf("The database %q is stopped. The backup is taken when it runs again.", db.Name))
		}
		return engine.ObservedBackup{Phase: v1alpha1.PhasePending, Reason: "Starting", Message: "The backup is starting."},
			own(ctx, c, b, db.Name, &cnpgv1.Backup{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}, Spec: cnpgv1.BackupSpec{
				Cluster: cnpgv1.LocalObjectReference{Name: db.Name}, Method: cnpgv1.BackupMethodPlugin,
				PluginConfiguration: &cnpgv1.BackupPluginConfiguration{Name: backupPlugin},
			}})
	}
	switch taken.Status.Phase {
	case cnpgv1.BackupPhaseCompleted:
	case cnpgv1.BackupPhaseFailed:
		// The operator's own words can hold output of the tools it ran, and are not repeated.
		return engine.ObservedBackup{Phase: v1alpha1.PhaseFailed, Reason: "BackupFailed",
			Message: "The backup failed. Check that the object store works, and take another."}, nil
	default:
		var cluster cnpgv1.Cluster
		if err := c.Get(ctx, client.ObjectKeyFromObject(db), &cluster); err == nil && archiveFails(&cluster, time.Now()) {
			return pending("ArchiveFailing", "The backup waits for the log of the database, which the object store does not take. Check the object store and its keys; the backup then completes by itself.")
		}
		return pending("Running", "The backup is being taken.")
	}

	path := backupPath(db, store)
	base := objectstore.Path(path, "base", taken.Status.BackupID) + "/"
	objects, err := store.Contents.List(ctx, base)
	if err != nil {
		return engine.ObservedBackup{}, err
	}
	size := resource.NewQuantity(0, resource.BinarySI)
	for _, o := range objects {
		if o.Key == base+keepMarker {
			continue // From an earlier try, whose result was not recorded.
		}
		size.Add(*resource.NewQuantity(o.Size, resource.BinarySI))
	}
	if err := store.Contents.Put(ctx, base+keepMarker, []byte(keepAlone)); err != nil {
		return engine.ObservedBackup{}, err
	}
	return engine.ObservedBackup{Phase: v1alpha1.PhaseReady, Reason: "Complete", Message: "The backup is complete. It is kept until it is deleted.",
		Path: path, ID: taken.Status.BackupID, Version: db.Status.Version, Size: size, CompletedAt: taken.Status.StoppedAt}, nil
}

func (postgres) DeleteBackup(ctx context.Context, b *v1alpha1.Backup, store engine.Store, inUse bool) error {
	if b.Status.Path == "" || b.Status.ID == "" {
		return nil // It never completed. What there is of it goes with the database's retention.
	}
	base := objectstore.Path(b.Status.Path, "base") + "/"
	if inUse {
		// Within the retention period, a point in time may still be restored from it. From here on
		// it is an ordinary backup, which goes with the others of its age.
		return store.Contents.Delete(ctx, base+b.Status.ID+"/"+keepMarker)
	}
	// Nothing looks after the store of a database that is gone.
	if err := deleteBelow(ctx, store.Contents, base+b.Status.ID+"/"); err != nil {
		return err
	}
	left, err := store.Contents.Folders(ctx, base)
	if err != nil || len(left) > 0 {
		return err
	}
	return deleteBelow(ctx, store.Contents, b.Status.Path+"/")
}

func deleteBelow(ctx context.Context, store objectstore.Store, prefix string) error {
	objects, err := store.List(ctx, prefix)
	if err != nil {
		return err
	}
	for _, o := range objects {
		if err := store.Delete(ctx, o.Key); err != nil {
			return err
		}
	}
	return nil
}
