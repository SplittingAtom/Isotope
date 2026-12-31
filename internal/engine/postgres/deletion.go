package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/objectstore"
)

// stopPatience is how long to wait for a clean stop before a delete. The operator stops only a
// database that is healthy, and one that is not has to be deletable too.
const stopPatience = 10 * time.Minute

func (postgres) BackupPath(db *v1alpha1.Database, store engine.Store) string {
	return backupPath(db, store)
}

// Preserve stops the database once it has a base backup. A server that stops first archives all
// of its log, so that the last thing written can be restored.
func (p postgres) Preserve(ctx context.Context, c client.Client, db *v1alpha1.Database, store engine.Store) (*v1alpha1.RecoveryStatus, string, error) {
	var cluster cnpgv1.Cluster
	if err := c.Get(ctx, client.ObjectKeyFromObject(db), &cluster); apierrors.IsNotFound(err) {
		return db.Status.Recovery, "", nil // This was done before.
	} else if err != nil {
		return nil, "", err
	}
	if !cluster.DeletionTimestamp.IsZero() {
		return db.Status.Recovery, "", nil
	}
	if j := journeyOf(&cluster); j != nil && j.upgrading(&cluster) && db.Status.Recovery != nil {
		return db.Status.Recovery, "", nil // It was stopped for the upgrade, with everything in its backups.
	}
	if cluster.Status.CurrentPrimary == "" {
		return nil, "", nil // It never ran, so there is nothing in it.
	}
	points, err := recovery(ctx, c, db, &cluster, store)
	if err != nil {
		return nil, "", err
	}
	if points == nil {
		return nil, "The object store does not answer, or has no logs of this database yet. The database is deleted when its backups are there.", nil
	}
	if points.EarliestPoint == nil {
		if err := hibernate(ctx, c, &cluster, "off"); err != nil {
			return nil, "", err
		}
		if cluster.Status.ReadyInstances > 0 && meta.FindStatusCondition(cluster.Status.Conditions, hibernationAnnotation) == nil {
			if err := first(ctx, c, db, &cluster); err != nil {
				return nil, "", err
			}
		}
		return nil, "The first backup is not complete yet. The database is deleted when there is one to restore it from.", nil
	}
	// The condition can be left from an earlier stop, unless this one was asked for before.
	if cluster.Annotations[hibernationAnnotation] == "on" && meta.IsStatusConditionTrue(cluster.Status.Conditions, hibernationAnnotation) {
		return points, "", nil
	}
	if cluster.Annotations[hibernationAnnotation] != "on" {
		if at, err := p.Mark(ctx, c, db, false); err == nil {
			metav1.SetMetaDataAnnotation(&cluster.ObjectMeta, markedAnnotation, at.UTC().Format(time.RFC3339))
		}
	}
	if err := hibernate(ctx, c, &cluster, "on"); err != nil {
		return nil, "", err
	}
	if time.Since(db.DeletionTimestamp.Time) > stopPatience {
		if cluster.Status.ReadyInstances == 0 {
			return points, "", nil // Nothing runs that could write.
		}
		if err := p.archiveNow(ctx, c, db); err != nil {
			return nil, "The database does not stop, and its last changes are not in its backups: " + err.Error() + ".", nil
		}
		points, err = recovery(ctx, c, db, &cluster, store)
		return points, "", err
	}
	return nil, "The database is being stopped, so that its last changes are in its backups.", nil
}

func hibernate(ctx context.Context, c client.Client, cluster *cnpgv1.Cluster, to string) error {
	if cluster.Annotations[hibernationAnnotation] == to {
		return nil
	}
	// Another annotation may have been set on it, so the patch says both.
	annotations := map[string]string{hibernationAnnotation: to}
	if at := cluster.Annotations[markedAnnotation]; at != "" {
		annotations[markedAnnotation] = at
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": annotations}})
	if err != nil {
		return err
	}
	return c.Patch(ctx, cluster, client.RawPatch(types.MergePatchType, patch))
}

// archiveNow has the primary end the piece of the log it is writing, and waits until that is in
// the store.
func (p postgres) archiveNow(ctx context.Context, c client.Client, db *v1alpha1.Database) error {
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return archiveNow(ctx, conn)
}

// Expire removes what is in the folder of a database that is gone. While a named backup is left,
// the logs stay with it.
func (postgres) Expire(ctx context.Context, store engine.Store, path string, except []string) error {
	if len(except) == 0 {
		return deleteBelow(ctx, store.Contents, path+"/")
	}
	base := objectstore.Path(path, "base") + "/"
	taken, err := store.Contents.Folders(ctx, base)
	if err != nil {
		return err
	}
	for _, id := range taken {
		if slices.Contains(except, id) {
			continue
		}
		if err := deleteBelow(ctx, store.Contents, base+id+"/"); err != nil {
			return fmt.Errorf("the backup %s: %w", id, err)
		}
	}
	return nil
}
