package controller

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/operation"
)

// keepEarlier notes a database as it was before an upgrade to another major version, once it runs
// that. Its backups from before are in a folder of their own, which nothing else looks after now.
// They are the way back (R-UPG-4), and expire as if the database had been deleted.
func (r *databaseReconciler) keepEarlier(ctx context.Context, db *v1alpha1.Database, version string) error {
	points := db.Status.Recovery
	if db.Status.Version == "" || version == "" || points == nil || points.EarliestPoint == nil || db.Annotations[v1alpha1.AnnotationRehearsal] != "" {
		return nil
	}
	e, err := r.engines.For(db)
	if err != nil {
		return nil //nolint:nilerr // Nothing runs a database of an unknown engine.
	}
	store, problem, err := r.stores.of(ctx, db.Namespace)
	if err != nil || problem != "" {
		return err
	}
	after := db.DeepCopy()
	after.Status.Version = version
	path := e.BackupPath(db, store)
	if e.BackupPath(after, store) == path {
		return nil
	}
	to := asItRan(after).Postgres.Version
	now := metav1.Now()
	d := &v1alpha1.DeletedDatabase{ObjectMeta: metav1.ObjectMeta{Name: db.Name + "-before-" + to, Namespace: db.Namespace, Finalizers: []string{deletedFinalizer}},
		Spec: v1alpha1.DeletedDatabaseSpec{Name: db.Name, UpgradedTo: to, UID: db.UID, Database: asItRan(db), Version: db.Status.Version, Path: path,
			EarliestPoint: points.EarliestPoint, LatestPoint: points.LatestPoint, DeletedAt: now, ExpiresAt: metav1.NewTime(now.AddDate(0, 0, int(max(db.Spec.Backup.RetentionDays, 1))))}}
	err = r.note(ctx, db, d)
	if apierrors.IsAlreadyExists(err) { // Of an earlier database with this name.
		d.Name, d.ResourceVersion = operation.Name(db, "before-"+to), ""
		err = r.note(ctx, db, d)
	}
	return err
}

// noteMajor writes down the last major upgrade. Of one that failed, the database itself knows
// nothing any more once it is back at the version it had.
func noteMajor(db *v1alpha1.Database, seen *v1alpha1.MajorUpgradeStatus) {
	if failedMajor(db) {
		u := &v1alpha1.MajorUpgradeStatus{From: db.Status.Version, To: db.Spec.Postgres.Version, Failure: db.Status.LastOperation.Message}
		if seen != nil && seen.To == u.To {
			u.StoppedAt = seen.StoppedAt
		}
		db.Status.MajorUpgrade = u
		return
	}
	// An earlier one that went well does not take the place of a later one that did not.
	if last := db.Status.MajorUpgrade; last != nil && last.Failure != "" && (seen == nil || seen.To != last.To) {
		return
	}
	db.Status.MajorUpgrade = seen
}

// failedMajor says whether the operation has failed that should have brought a database to the major
// version in its spec.
func failedMajor(db *v1alpha1.Database) bool {
	last := db.Status.LastOperation
	return operation.Between(db) && last != nil && last.Name == operation.Change(db, db.Generation) && last.Phase == v1alpha1.OperationFailed
}

// goBack gives a database the major version again that it runs, after an upgrade that failed. The
// engine does the rest.
func (r *databaseReconciler) goBack(ctx context.Context, db *v1alpha1.Database) error {
	if !failedMajor(db) || db.Annotations[v1alpha1.AnnotationRehearsal] != "" {
		return nil
	}
	found, wanted := db.DeepCopy(), db.DeepCopy()
	wanted.Spec = asItRan(db)
	operation.Stamp(wanted, operation.Request{Operation: operation.Change(db, db.Generation+1), Type: v1alpha1.OperationUpdate,
		Requester: v1alpha1.Requester{Kind: "system", Name: "Return to Postgres " + wanted.Spec.Postgres.Version}})
	err := r.Patch(ctx, wanted, locked(found))
	if err == nil {
		db.Generation = wanted.Generation
	}
	if apierrors.IsConflict(err) {
		return nil // It is looked at again.
	}
	return client.IgnoreNotFound(err)
}

// discard ends a copy that was there for a rehearsal, with its backups, and says whether that is
// done.
func (r *databaseReconciler) discard(ctx context.Context, db *v1alpha1.Database) (bool, error) {
	e, err := r.engines.For(db)
	if err != nil {
		return true, nil //nolint:nilerr // Nothing runs a database of an unknown engine.
	}
	if gone, err := e.Delete(ctx, r.Client, db); err != nil || !gone {
		return false, err
	}
	store, problem, err := r.stores.of(ctx, db.Namespace)
	if err != nil {
		return false, err
	}
	if problem != "" {
		return true, nil // They stay behind in a store that is not there. Nobody waits for them.
	}
	for path := range folders(e, db, store) {
		if err := e.Expire(ctx, store, path, nil); err != nil {
			return false, fmt.Errorf("the backups of a rehearsal: %w", err)
		}
	}
	return true, nil
}

// folders are those that the backups of a database can be in, of the versions before and after an
// upgrade.
func folders(e engine.Engine, db *v1alpha1.Database, store engine.Store) map[string]bool {
	all := map[string]bool{e.BackupPath(db, store): true}
	versions := []string{}
	if db.Spec.Postgres != nil {
		versions = append(versions, db.Spec.Postgres.Version)
	}
	if u := db.Status.MajorUpgrade; u != nil {
		versions = append(versions, u.From, u.To)
	}
	for _, version := range versions {
		at := db.DeepCopy()
		at.Status.Version = version
		all[e.BackupPath(at, store)] = true
	}
	return all
}
