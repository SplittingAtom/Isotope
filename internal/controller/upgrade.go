package controller

import (
	"context"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1 "k8s.io/api/core/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/maintenance"
	"github.com/splittingatom/isotope/internal/operation"
)

// window is the maintenance window of a database.
func (r *databaseReconciler) window(ctx context.Context, db *v1alpha1.Database) (v1alpha1.MaintenanceWindow, error) {
	var namespace corev1.Namespace
	if err := r.Get(ctx, client.ObjectKey{Name: db.Namespace}, &namespace); err != nil {
		return v1alpha1.MaintenanceWindow{}, err
	}
	var p v1alpha1.Project
	if err := r.Get(ctx, client.ObjectKey{Name: namespace.Labels[LabelProject]}, &p); client.IgnoreNotFound(err) != nil {
		return v1alpha1.MaintenanceWindow{}, err
	}
	return maintenance.Window(db, &p), nil
}

// windowOpen says whether a database may restart now for a new version of what it runs on. With
// a minor upgrade due it does not: that restarts it too, and once is enough.
func (r *databaseReconciler) windowOpen(ctx context.Context, db *v1alpha1.Database) (bool, error) {
	window, err := r.window(ctx, db)
	now := r.now()
	if err != nil || !maintenance.Next(window, db, now).Equal(now.UTC()) {
		return false, err
	}
	return db.Status.Upgrade == nil || db.Status.Upgrade.DueAt.After(now), nil
}

// plan notes the upgrade a database could have, and when it gets it.
func (r *databaseReconciler) plan(ctx context.Context, db *v1alpha1.Database, available *engine.Upgrade) error {
	if available == nil {
		db.Status.Upgrade = nil
		return nil
	}
	window, err := r.window(ctx, db)
	if err != nil {
		return err
	}
	limits, err := r.settings.Get(ctx)
	if err != nil {
		return err
	}
	now := r.now()
	// A later version takes the place of one that is waiting, and not its turn: putting it off has
	// a limit from the first one on.
	since := metav1.NewTime(now.Truncate(time.Second))
	if last := db.Status.Upgrade; last != nil {
		since = last.Since
	}
	// The last window within the limit, so that waiting for one does not go beyond it.
	last := maintenance.Next(window, db, since.AddDate(0, 0, int(*limits.MaxUpgradeDeferralDays)-7))
	from := now
	if later := db.Spec.UpgradeNotBefore; later != nil && later.After(from) {
		from = later.Time
		if from.After(last) && last.After(now) { // The window or the limit has changed since.
			from = last
		}
	}
	due := maintenance.Next(window, db, from)
	if was := db.Status.Upgrade; was != nil && due.Equal(now) && was.DueAt.Before(&metav1.Time{Time: due}) && due.Sub(was.DueAt.Time) < maintenance.Open {
		due = was.DueAt.Time // The window is open. It does not move with every look.
	}
	db.Status.Upgrade = &v1alpha1.UpgradeStatus{Version: available.Version, Release: available.Release, Since: since,
		DueAt: metav1.NewTime(due.Truncate(time.Second)), DeferrableUntil: metav1.NewTime(last.Truncate(time.Second))}
	return nil
}

// upgrade starts the upgrade of a database when it is due. As with storage, it is a change like
// any other.
func (r *databaseReconciler) upgrade(ctx context.Context, db *v1alpha1.Database) error {
	due := db.Status.Upgrade
	if due == nil || db.Status.Phase != v1alpha1.PhaseReady || r.now().Before(due.DueAt.Time) || db.Spec.Postgres == nil {
		return nil
	}
	found, wanted := db.DeepCopy(), db.DeepCopy()
	wanted.Spec.Postgres.Release = due.Release
	// An earlier deferral was for this one, and not for the next.
	wanted.Spec.UpgradeNotBefore = nil
	operation.Stamp(wanted, operation.Request{Operation: operation.Change(db, db.Generation+1), Type: v1alpha1.OperationMinorUpgrade, Requester: v1alpha1.Requester{Kind: "system", Name: "Maintenance window"}})
	err := r.Patch(ctx, wanted, locked(found))
	if apierrors.IsConflict(err) || apierrors.IsInvalid(err) || apierrors.IsForbidden(err) {
		return nil // Something is running, or another version was published. It is looked at again.
	}
	return client.IgnoreNotFound(err)
}

func (r *databaseReconciler) now() time.Time {
	if r.clock != nil {
		return r.clock()
	}
	return time.Now()
}
