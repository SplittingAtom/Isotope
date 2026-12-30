package controller

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/operation"
)

// fullAt is the percentage of its storage at which a database grows, or says that it cannot.
// It leaves time: usage is looked at once a minute.
const fullAt = 80

// smallestGrowth is how much is added at least. Many stores change a volume only every few hours.
var smallestGrowth = resource.MustParse("1Gi")

// larger returns the next size: a quarter more, in whole Gi, and no more than the limit.
func larger(now, limit resource.Quantity) resource.Quantity {
	const gi = 1 << 30
	next := now.Value() + max(now.Value()/4, smallestGrowth.Value())
	next = (next + gi - 1) / gi * gi
	if next >= limit.Value() {
		return limit.DeepCopy()
	}
	return *resource.NewQuantity(next, resource.BinarySI)
}

// measure notes how full the storage of a running database is. The status keeps what it said
// when this cannot be found out.
func (r *databaseReconciler) measure(ctx context.Context, db *v1alpha1.Database, seen engine.Observed) {
	size := db.Spec.Storage.Value()
	switch {
	case size <= 0:
		return
	case seen.StorageFull:
		db.Status.StorageUsedPercent = 100
	case seen.Phase == v1alpha1.PhaseReady:
		e, err := r.engines.For(db)
		if err != nil {
			return
		}
		used, err := e.StorageUsed(ctx, r.Client, db)
		if err != nil {
			ctrl.LoggerFrom(ctx).V(1).Info("the storage in use is not known", "error", err.Error())
			return
		}
		db.Status.StorageUsedPercent = int32(min(100, used*100/size)) //nolint:gosec // At most 100.
	default:
		return
	}
	limit := db.Spec.StorageGrowthLimit
	enough := metav1.Condition{Type: v1alpha1.ConditionStorage, Status: metav1.ConditionTrue, Reason: "Enough", Message: "There is enough storage.", ObservedGeneration: db.Generation}
	if db.Status.StorageUsedPercent >= fullAt {
		full := "The storage of " + db.Spec.Storage.String() + " is nearly full"
		enough.Status = metav1.ConditionFalse
		switch {
		case limit == nil:
			enough.Reason, enough.Message = "GrowthOff", full+", and automatic growth is off. Give the database more storage, or turn automatic growth on."
		case limit.Cmp(db.Spec.Storage) <= 0:
			enough.Reason, enough.Message = "AtLimit", full+", and automatic growth has reached its limit. Raise the limit, or make room."
		default:
			enough.Reason, enough.Message = "Growing", full+", and is about to grow."
			// Why it could not grow, until it does.
			if last := meta.FindStatusCondition(db.Status.Conditions, v1alpha1.ConditionStorage); last != nil && last.Reason == reasonCannotGrow && last.ObservedGeneration == db.Generation {
				enough.Reason, enough.Message = last.Reason, last.Message
			}
		}
	}
	meta.SetStatusCondition(&db.Status.Conditions, enough)
}

const reasonCannotGrow = "CannotGrow"

// grow asks for more storage when the database may have it and needs it. It is a change like any
// other: it is checked against the quota, waits for what is running, and is an operation.
func (r *databaseReconciler) grow(ctx context.Context, db *v1alpha1.Database) error {
	limit := db.Spec.StorageGrowthLimit
	storage := meta.FindStatusCondition(db.Status.Conditions, v1alpha1.ConditionStorage)
	if storage == nil || storage.Status != metav1.ConditionFalse || storage.ObservedGeneration != db.Generation || limit == nil || limit.Cmp(db.Spec.Storage) <= 0 {
		return nil
	}
	// A full database does not run until its volumes are larger. One step has to be over before
	// the next.
	if last := db.Status.LastOperation; last == nil || !operation.Finished(last.Phase) && last.Type == v1alpha1.OperationResize {
		return nil
	}
	found := db.DeepCopy()
	wanted := db.DeepCopy()
	wanted.Spec.Storage = larger(db.Spec.Storage, *limit)
	operation.Stamp(wanted, operation.Request{Operation: operation.Change(db, db.Generation+1), Type: v1alpha1.OperationResize, Requester: v1alpha1.Requester{Kind: "system", Name: "Automatic storage growth"}})
	err := r.Patch(ctx, wanted, locked(found))
	if err == nil || apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
		return nil // Something is running, or changed. It is looked at again.
	}
	if !apierrors.IsInvalid(err) && !apierrors.IsForbidden(err) {
		return err
	}
	why := fmt.Sprintf("The storage of %s is nearly full, and cannot grow: %s", db.Spec.Storage.String(), refusal(err))
	if !meta.SetStatusCondition(&db.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionStorage, Status: metav1.ConditionFalse, Reason: reasonCannotGrow, Message: why, ObservedGeneration: db.Generation}) {
		return nil
	}
	return r.Status().Update(ctx, db)
}

// refusal is what the admission check said, without what Kubernetes puts around it.
func refusal(err error) string {
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		if details := status.Status().Details; details != nil && len(details.Causes) > 0 {
			return details.Causes[0].Message
		}
	}
	return err.Error()
}
