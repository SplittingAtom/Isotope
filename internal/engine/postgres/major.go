package postgres

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/jackc/pgx/v5"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/invalid"
)

// +kubebuilder:rbac:groups="",resources=pods/log,verbs=get

// An upgrade to another major version goes in steps (R-UPG-4). Each is taken again until the next
// one can be, so that it does not matter when the controller restarts.
//
//  1. The check is made once more, and a fresh backup taken. The database serves.
//  2. The database is stopped, so that everything it ever wrote is in the backups of its version.
//  3. The operator is given the new version, and runs pg_upgrade on the volume of the primary. From
//     here on the backups go to a folder of their own.
//  4. The database serves again. Its statistics are refreshed, and a new base backup is taken.
//
// Up to the end of step 3 the way back is to give the operator the old version again. The controller
// does that by setting the spec back when the operation has failed.
const (
	// journeyAnnotation holds the journey of a cluster from one major version to another.
	journeyAnnotation = "isotope.splittingatom.io/major-upgrade"
	upgradeJob        = "major-upgrade"
	// startPatience is how long the operator has to start the upgrade of a stopped database.
	startPatience = 10 * time.Minute
	// roomNeeded is the percentage of storage in use above which there is no room for the files of
	// the new version beside those of the old one.
	roomNeeded = 90
)

// journey is how far such an upgrade is, and what it takes to go back.
type journey struct {
	// From is the version before, with what it ran on.
	From       string `json:"from,omitempty"`
	Image      string `json:"image,omitempty"`
	Extensions string `json:"extensions,omitempty"`
	// To is the major version after.
	To string `json:"to,omitempty"`
	// StoppedAt, SwitchedAt and ServingAt are when the steps 2, 3 and 4 began.
	StoppedAt  *metav1.Time `json:"stoppedAt,omitempty"`
	SwitchedAt *metav1.Time `json:"switchedAt,omitempty"`
	ServingAt  *metav1.Time `json:"servingAt,omitempty"`
	Analyzed   bool         `json:"analyzed,omitempty"`
	Done       bool         `json:"done,omitempty"`
	// Since is when the folder of the version before began, if an upgrade began that too.
	Since *metav1.Time `json:"since,omitempty"`
}

func (j *journey) text() string {
	content, _ := json.Marshal(j) // Strings and times, so it cannot fail.
	return string(content)
}

func journeyOf(cluster *cnpgv1.Cluster) *journey {
	var j journey
	if cluster == nil || json.Unmarshal([]byte(cluster.Annotations[journeyAnnotation]), &j) != nil {
		return nil
	}
	return &j
}

// upgrading says whether the operator was given the new version and the data is not there yet.
func (j *journey) upgrading(cluster *cnpgv1.Cluster) bool {
	return j.SwitchedAt != nil && !j.Done && j.ServingAt == nil && dataMajor(cluster) != j.To
}

func (j *journey) status() *v1alpha1.MajorUpgradeStatus {
	if j == nil || j.StoppedAt == nil {
		return nil
	}
	return &v1alpha1.MajorUpgradeStatus{From: j.From, To: j.To, StoppedAt: j.StoppedAt, ServingAt: j.ServingAt}
}

// folderSince is when the folder that a cluster backs up to began, or no time when that was with
// the database.
func folderSince(cluster *cnpgv1.Cluster) time.Time {
	j := journeyOf(cluster)
	switch {
	case j == nil:
	case j.SwitchedAt != nil:
		return j.SwitchedAt.Time
	case j.Since != nil:
		return j.Since.Time
	}
	return time.Time{}
}

// inFolder says whether a backup is in the folder that began then. Kubernetes knows the time to the
// second, and the backup from right before an upgrade can be from the same one.
func inFolder(db *v1alpha1.Database, b *cnpgv1.Backup, since time.Time) bool {
	return !b.CreationTimestamp.Time.Before(since) && !strings.HasPrefix(b.Name, beforeName(db, majorOf(db)))
}

// beforeName is how the names begin of the backups from right before upgrades to a version.
func beforeName(db *v1alpha1.Database, major string) string {
	return fmt.Sprintf("%s-before-%s-", db.Name, major)
}

func majorIn(version string) string {
	major, _, _ := strings.Cut(version, ".")
	return major
}

// majorOf is the major version that a database runs, which during an upgrade is not what its spec
// asks for.
func majorOf(db *v1alpha1.Database) string {
	if db.Status.Version != "" || db.Spec.Postgres == nil {
		return majorIn(db.Status.Version)
	}
	return db.Spec.Postgres.Version
}

// dataMajor is the major version that the files of a cluster are of.
func dataMajor(cluster *cnpgv1.Cluster) string {
	if info := cluster.Status.PGDataImageInfo; info != nil && info.MajorVersion > 0 {
		return strconv.Itoa(info.MajorVersion)
	}
	if j := journeyOf(cluster); j != nil && j.From != "" && !j.Done && j.ServingAt == nil {
		return majorIn(j.From)
	}
	return majorIn(cluster.Annotations[versionAnnotation])
}

// at is a database as it is at a version, whatever its spec asks for.
func at(db *v1alpha1.Database, major string, state string) *v1alpha1.Database {
	db = db.DeepCopy()
	db.Spec.Postgres.Version, db.Spec.State = major, state
	if majorIn(db.Status.Version) != major {
		db.Status.Version = major
	}
	return db
}

// travel takes a database that has been running a step closer to the major version it asks for.
func (p postgres) travel(ctx context.Context, c client.Client, db *v1alpha1.Database, running *cnpgv1.Cluster, do func(*v1alpha1.Database, *cnpgv1.Cluster, *journey) (engine.Observed, error)) (engine.Observed, error) {
	j, wanted, has := journeyOf(running), db.Spec.Postgres.Version, dataMajor(running)
	switch {
	case has == wanted && j != nil && !j.Done && j.To == wanted:
		return p.arrive(ctx, c, db, j, do)
	case has == wanted && j != nil && !j.Done:
		return back(db, running, j, do)
	case has == wanted || has == "":
		o, err := do(at(db, wanted, db.Spec.State), nil, j)
		o.MajorUpgrade = j.status()
		return o, err
	}

	o, err := p.leave(ctx, c, db, running, has, do)
	o.Upgrade = nil
	if err != nil {
		return o, err
	}
	if j := journeyOf(running); j != nil && !j.Done {
		o.Version, o.MajorUpgrade = j.From, j.status()
	}
	return o, nil
}

// leave takes the steps 1 to 3.
func (p postgres) leave(ctx context.Context, c client.Client, db *v1alpha1.Database, running *cnpgv1.Cluster, has string, do func(*v1alpha1.Database, *cnpgv1.Cluster, *journey) (engine.Observed, error)) (engine.Observed, error) {
	j, wanted := journeyOf(running), db.Spec.Postgres.Version
	pending := func(o engine.Observed, reason, format string, args ...any) (engine.Observed, error) {
		o.Phase, o.Lasting, o.Reason, o.Message = v1alpha1.PhasePending, false, reason, fmt.Sprintf(format, args...)
		return o, nil
	}
	fail := func(o engine.Observed, reason, format string, args ...any) (engine.Observed, error) {
		o.Phase, o.Lasting, o.Reason, o.Message = v1alpha1.PhaseFailed, true, reason, fmt.Sprintf(format, args...)
		return o, nil
	}
	serving := at(db, has, v1alpha1.StateRunning)
	if j == nil || j.Done {
		var since *metav1.Time
		if start := folderSince(running); !start.IsZero() {
			since = &metav1.Time{Time: start}
		}
		o, err := do(serving, nil, j)
		if err != nil || o.Phase != v1alpha1.PhaseReady {
			return o, err
		}
		serving.Status.Phase = v1alpha1.PhaseReady // As it says of itself, whatever the operation does to that.
		blockers, err := p.CheckUpgrade(ctx, c, serving, wanted)
		if err != nil {
			return o, err
		}
		if len(blockers) > 0 {
			return fail(o, "UpgradeBlocked", "Nothing was changed. The database cannot be upgraded to Postgres %s: %s.", wanted, strings.Join(blockers, "; "))
		}
		done, failed, err := fresh(ctx, c, db, wanted)
		switch {
		case err != nil:
			return o, err
		case failed:
			return fail(o, "BackupFailed", "Nothing was changed. The backup before the upgrade failed. Check that the object store works, and try again.")
		case !done:
			return pending(o, "BackingUp", "A fresh backup is being taken. The database serves meanwhile.")
		}
		now := metav1.Now()
		next := &journey{From: running.Annotations[versionAnnotation], Image: running.Spec.ImageName, Extensions: running.Annotations[extensionsAnnotation], To: wanted, StoppedAt: &now, Since: since}
		if o, err = do(at(db, has, v1alpha1.StateStopped), nil, next); err != nil {
			return o, err
		}
		return pending(o, "Stopping", "The database is being stopped, so that everything in it is in its backups.")
	}

	if j.SwitchedAt == nil {
		o, err := do(at(db, has, v1alpha1.StateStopped), nil, j)
		if err != nil {
			return o, err
		}
		preserved := o.Phase == v1alpha1.PhaseStopped && o.Recovery != nil && o.Recovery.EarliestPoint != nil
		if !preserved {
			if time.Since(j.StoppedAt.Time) > stopPatience {
				return fail(o, "DidNotStop", "The database did not stop with everything in its backups. It is returning to Postgres %s, with nothing changed.", has)
			}
			return pending(o, "Stopping", "The database is being stopped, so that everything in it is in its backups.")
		}
		if known := db.Status.Recovery; known == nil || !known.LatestPoint.Equal(o.Recovery.LatestPoint) || known.EarliestPoint == nil {
			// Written down before anything goes on. It is what can be restored if the upgrade was a mistake.
			return pending(o, "Stopping", "The database is stopped, and everything in it is in its backups.")
		}
		var catalog v1alpha1.PostgresCatalog
		if err := c.Get(ctx, client.ObjectKey{Name: catalogName}, &catalog); client.IgnoreNotFound(err) != nil {
			return o, err
		}
		base, obstacle := ahead(&catalog, running, serving, wanted)
		if obstacle != "" {
			return fail(o, "UpgradeBlocked", "Nothing was changed. The database cannot be upgraded to Postgres %s: %s.", wanted, obstacle)
		}
		now := metav1.Now()
		next := *j
		next.SwitchedAt = &now
		points := o.Recovery
		if o, err = do(at(db, wanted, v1alpha1.StateRunning), base, &next); err != nil || o.Phase == v1alpha1.PhaseFailed && o.Lasting {
			return o, err
		}
		o.Recovery = points
		return pending(o, "Upgrading", "The files of the database are being upgraded to Postgres %s.", wanted)
	}

	o, err := do(at(db, wanted, v1alpha1.StateRunning), nil, j)
	if err != nil {
		return o, err
	}
	o.Recovery = nil
	failed, started, why, err := p.upgraded(ctx, c, db)
	switch {
	case err != nil:
		return o, err
	case failed:
		if why != "" {
			why = " Postgres says: " + why
		}
		return fail(o, "UpgradeFailed", "The upgrade to Postgres %s failed. The database is returning to Postgres %s, with its data as it was.%s", wanted, has, why)
	case !started && time.Since(j.SwitchedAt.Time) > startPatience:
		return fail(o, "UpgradeNotStarted", "The upgrade to Postgres %s could not start within %s. The database is returning to Postgres %s, with its data as it was.", wanted, startPatience, has)
	}
	return pending(o, "Upgrading", "The files of the database are being upgraded to Postgres %s.", wanted)
}

// ahead is a cluster as if it ran the next major version already.
func ahead(catalog *v1alpha1.PostgresCatalog, running *cnpgv1.Cluster, db *v1alpha1.Database, wanted string) (*cnpgv1.Cluster, string) {
	published, missing := find(catalog, wanted)
	if missing != "" {
		return nil, missing
	}
	entries := map[string]v1alpha1.CatalogExtension{}
	for _, name := range extensions(db) {
		e, missing := offered(published, name)
		if missing != "" {
			return nil, missing
		}
		entries[name] = e
	}
	definitions, _ := json.Marshal(entries) // Strings only, so it cannot fail.
	base := running.DeepCopy()
	base.Spec.ImageName = published.Image
	base.Annotations[versionAnnotation], base.Annotations[extensionsAnnotation] = published.Version, string(definitions)
	return base, ""
}

// back gives the operator the version again that the data is of.
func back(db *v1alpha1.Database, running *cnpgv1.Cluster, j *journey, do func(*v1alpha1.Database, *cnpgv1.Cluster, *journey) (engine.Observed, error)) (engine.Observed, error) {
	base := running.DeepCopy()
	base.Spec.ImageName = j.Image
	base.Annotations[versionAnnotation], base.Annotations[extensionsAnnotation] = j.From, j.Extensions
	var before *journey
	if j.Since != nil {
		before = &journey{Since: j.Since, Done: true}
	}
	o, err := do(at(db, db.Spec.Postgres.Version, db.Spec.State), base, before)
	if err == nil && o.Phase != v1alpha1.PhaseFailed && o.Phase != v1alpha1.PhaseStopped {
		// What it says of itself may still be from before.
		o.Phase, o.Reason, o.Message = v1alpha1.PhasePending, "Returning", "The database is returning to Postgres "+j.From+"."
	}
	o.Version, o.Recovery = j.From, nil
	return o, err
}

// arrive takes step 4.
func (p postgres) arrive(ctx context.Context, c client.Client, db *v1alpha1.Database, j *journey, do func(*v1alpha1.Database, *cnpgv1.Cluster, *journey) (engine.Observed, error)) (engine.Observed, error) {
	next := *j
	o, err := do(at(db, j.To, db.Spec.State), nil, &next)
	o.MajorUpgrade, o.Upgrade = next.status(), nil
	if err != nil || o.Phase != v1alpha1.PhaseReady {
		if err == nil && o.Phase == v1alpha1.PhasePending && next.ServingAt == nil {
			o.Reason, o.Message = "Starting", "The files are upgraded, and the database is starting with Postgres "+j.To+"."
		}
		return o, err
	}
	points := o.Recovery
	if next.ServingAt == nil {
		now := metav1.Now()
		next.ServingAt = &now
	}
	reason, message := "BackingUp", "The database serves again. The first backup of the new version is being taken."
	if !next.Analyzed {
		left, err := p.analyze(ctx, c, db)
		switch {
		case err != nil:
			reason, message = "RefreshingStatistics", "The database serves again. Its statistics could not be refreshed yet: "+err.Error()+"."
		case left > 0:
			reason, message = "RefreshingStatistics", fmt.Sprintf("The database serves again. Its statistics are being refreshed; %d tables are left.", left)
		default:
			next.Analyzed = true
		}
	}
	next.Done = next.Analyzed && points != nil && points.EarliestPoint != nil
	if next != *j {
		if o, err = do(at(db, j.To, db.Spec.State), nil, &next); err != nil {
			return o, err
		}
		o.Upgrade = nil
	}
	o.Recovery, o.MajorUpgrade = points, next.status()
	if !next.Done && o.Phase == v1alpha1.PhaseReady {
		o.Phase, o.Reason, o.Message = v1alpha1.PhasePending, reason, message
	}
	return o, nil
}

// fresh takes the backup right before an upgrade. Each try takes another.
func fresh(ctx context.Context, c client.Client, db *v1alpha1.Database, major string) (done, failed bool, err error) {
	key := client.ObjectKey{Namespace: db.Namespace, Name: beforeName(db, major) + strconv.FormatInt(db.Generation, 10)}
	var taken cnpgv1.Backup
	if err := c.Get(ctx, key, &taken); client.IgnoreNotFound(err) != nil {
		return false, false, err
	} else if err != nil {
		return false, false, own(ctx, c, db, db.Name, &cnpgv1.Backup{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}, Spec: cnpgv1.BackupSpec{
			Cluster: cnpgv1.LocalObjectReference{Name: db.Name}, Method: cnpgv1.BackupMethodPlugin,
			PluginConfiguration: &cnpgv1.BackupPluginConfiguration{Name: backupPlugin},
		}})
	}
	return taken.Status.Phase == cnpgv1.BackupPhaseCompleted, taken.Status.Phase == cnpgv1.BackupPhaseFailed, nil
}

// upgraded says whether pg_upgrade has failed, or has started at least, and what it said.
func (p postgres) upgraded(ctx context.Context, c client.Client, db *v1alpha1.Database) (failed, started bool, why string, err error) {
	var jobs batchv1.JobList
	if err := c.List(ctx, &jobs, client.InNamespace(db.Namespace), client.MatchingLabels{"cnpg.io/cluster": db.Name, "cnpg.io/jobRole": upgradeJob}); err != nil {
		return false, false, "", err
	}
	for _, job := range jobs.Items {
		if !job.DeletionTimestamp.IsZero() {
			continue
		}
		var pods corev1.PodList
		if err := c.List(ctx, &pods, client.InNamespace(db.Namespace), client.MatchingLabels{"batch.kubernetes.io/job-name": job.Name}); err != nil {
			return false, false, "", err
		}
		for _, pod := range pods.Items {
			started = started || pod.Status.Phase != corev1.PodPending
			if job.Status.Failed > 0 && p.logs != nil && why == "" {
				if text, err := p.logs(ctx, pod.Namespace, pod.Name, upgradeJob); err == nil {
					why = verdict(text)
				}
			}
		}
		failed = failed || job.Status.Failed > 0
		started = started || job.Status.Succeeded > 0
	}
	return failed, started, why, nil
}

// PodLogs reads the end of a container's log.
func PodLogs(cluster kubernetes.Interface) func(ctx context.Context, namespace, pod, container string) (string, error) {
	return func(ctx context.Context, namespace, pod, container string) (string, error) {
		lines := int64(200)
		stream, err := cluster.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{Container: container, TailLines: &lines}).Stream(ctx)
		if err != nil {
			return "", err
		}
		defer func() { _ = stream.Close() }()
		text, err := io.ReadAll(io.LimitReader(stream, 1<<20))
		return string(text), err
	}
}

// verdict is what pg_upgrade says of the check that failed. It names what is wrong in its own
// words, and neither data nor statements: those are in files that it points to.
func verdict(log string) string {
	const most = 500
	var said []string
	found := false
	for lines := bufio.NewScanner(strings.NewReader(log)); lines.Scan(); {
		var line struct{ Logger, Msg string }
		if json.Unmarshal(lines.Bytes(), &line) != nil || line.Logger != "pg_upgrade" {
			continue
		}
		text := strings.TrimSpace(line.Msg)
		if check, bad := strings.CutSuffix(text, "fatal"); bad {
			found, said = true, []string{strings.TrimSpace(check) + ":"}
			continue
		} else if check, bad := strings.CutSuffix(text, "*failure*"); bad {
			found, said = true, []string{strings.TrimSpace(check) + " failed."}
			continue
		}
		if found && text != "" && text != "Failure, exiting" && !strings.HasPrefix(text, "/") {
			said = append(said, text)
		}
	}
	text := strings.Join(said, " ")
	if at := strings.Index(text, " A list of "); at > 0 {
		text = text[:at]
	}
	if len(text) > most {
		text = text[:most] + "…"
	}
	return text
}

// checkMajor refuses a change of the major version that is no upgrade that could be made.
func checkMajor(catalog *v1alpha1.PostgresCatalog, before, after *v1alpha1.Database) error {
	const field = "spec.postgres.version"
	wanted := after.Spec.Postgres.Version
	if wanted == majorOf(before) {
		return nil // Back to what it runs, after an upgrade that failed.
	}
	same := after.DeepCopy()
	same.Spec.Postgres.Version = before.Spec.Postgres.Version
	if !equality.Semantic.DeepEqual(before.Spec, same.Spec) {
		return invalid.At(field, "an upgrade to another major version is a change of its own; make the other changes before or after it")
	}
	if blockers := obstacles(catalog, before, wanted); len(blockers) > 0 {
		return invalid.At(field, "the database %q cannot be upgraded to Postgres %s: %s", after.Name, wanted, strings.Join(blockers, "; "))
	}
	return nil
}

// obstacles are what stands in the way of an upgrade, as far as can be told without the database.
func obstacles(catalog *v1alpha1.PostgresCatalog, db *v1alpha1.Database, wanted string) (found []string) {
	add := func(format string, args ...any) { found = append(found, fmt.Sprintf(format, args...)) }
	has := majorOf(db)
	from, _ := strconv.Atoi(has)
	to, _ := strconv.Atoi(wanted)
	if to <= from {
		add("it runs Postgres %s, and an upgrade goes to a later version", has)
		return found
	}
	published, missing := find(catalog, wanted)
	if missing != "" {
		add("%s", missing)
		return found
	}
	if db.Spec.State == v1alpha1.StateStopped {
		add("it is stopped; start it first")
	} else if db.Status.Phase != v1alpha1.PhaseReady && db.Status.Phase != v1alpha1.PhaseChanging {
		add("it is not running as it should; look at its status first")
	}
	if db.Status.StorageUsedPercent >= roomNeeded {
		add("its storage is %d%% full, and the upgrade needs room; give it more storage first", db.Status.StorageUsedPercent)
	}
	for _, name := range extensions(db) {
		if _, missing := offered(published, name); missing != "" {
			add("the extension %q has no image for Postgres %s; disable it, or wait until there is one", name, wanted)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(db.Spec.Postgres.Parameters)) {
		if known, ok := settings[name]; ok && !slices.Contains(known.majors, wanted) {
			add("Postgres %s has no parameter %q; remove it from the database's parameters", wanted, name)
		}
	}
	return found
}

// CheckUpgrade adds to the obstacles those that only the database itself knows.
func (p postgres) CheckUpgrade(ctx context.Context, c client.Client, db *v1alpha1.Database, version string) ([]string, error) {
	var catalog v1alpha1.PostgresCatalog
	if err := c.Get(ctx, client.ObjectKey{Name: catalogName}, &catalog); client.IgnoreNotFound(err) != nil {
		return nil, err
	}
	found := obstacles(&catalog, db, version)
	if db.Spec.State == v1alpha1.StateStopped {
		return found, nil
	}
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		if len(found) > 0 {
			return found, nil
		}
		return nil, errors.New("the database does not answer")
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	inside, err := obstaclesInside(ctx, conn)
	return append(found, inside...), err
}

// obstaclesInside looks for what pg_upgrade is known to refuse and a user can have made.
func obstaclesInside(ctx context.Context, conn *pgx.Conn) (found []string, err error) {
	for _, look := range []struct{ query, says string }{
		{`SELECT format('%s.%s.%s (%s)', n.nspname, c.relname, a.attname, a.atttypid::regtype)
			FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.relkind IN ('r', 'm', 'i') AND NOT a.attisdropped AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_(toast|temp)'
			AND a.atttypid IN ('regcollation'::regtype, 'regconfig'::regtype, 'regdictionary'::regtype, 'regnamespace'::regtype, 'regoper'::regtype, 'regoperator'::regtype, 'regproc'::regtype, 'regprocedure'::regtype)
			ORDER BY 1 LIMIT 11`,
			"these columns have a type that refers to the system catalogs, which an upgrade cannot carry over; change them to text: %s"},
		{`SELECT slot_name::text FROM pg_replication_slots WHERE slot_type = 'logical' ORDER BY 1 LIMIT 11`,
			"these logical replication slots would be lost; drop them, and make them again afterwards: %s"},
		{`SELECT gid FROM pg_prepared_xacts ORDER BY 1 LIMIT 11`,
			"these prepared transactions are open; commit them or roll them back: %s"},
	} {
		rows, err := conn.Query(ctx, look.query)
		if err != nil {
			return nil, err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		if len(names) == 0 {
			continue
		}
		if len(names) > 10 {
			names[10] = "and more"
		}
		found = append(found, fmt.Sprintf(look.says, strings.Join(names, ", ")))
	}
	return found, nil
}

// analyze refreshes the statistics of the tables that have none since the upgrade, for as long as
// one look at a database may take, and says how many are left. One that cannot be analyzed is left
// to Postgres itself.
func (p postgres) analyze(ctx context.Context, c client.Client, db *v1alpha1.Database) (int, error) {
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		return 0, errors.New("the database does not answer")
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return analyze(ctx, conn, 20*time.Second)
}

func analyze(ctx context.Context, conn *pgx.Conn, patience time.Duration) (int, error) {
	rows, err := conn.Query(ctx, `SELECT format('%I.%I', s.schemaname, s.relname) FROM pg_stat_user_tables s JOIN pg_class c ON c.oid = s.relid
		WHERE s.last_analyze IS NULL AND c.relkind IN ('r', 'm', 'p') AND pg_has_role(current_user, c.relowner, 'USAGE') ORDER BY c.relpages DESC, 1`)
	if err != nil {
		return 0, err
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	until, done := time.Now().Add(patience), 0
	for i, table := range tables {
		if time.Now().After(until) {
			if done == 0 {
				return 0, nil // None of them can be. Waiting does not help.
			}
			return len(tables) - i, nil
		}
		if _, err := conn.Exec(ctx, "ANALYZE ONLY "+table); err == nil {
			done++
		} else if conn.IsClosed() || ctx.Err() != nil {
			return 0, errors.New("the connection was lost")
		}
	}
	return 0, nil
}
