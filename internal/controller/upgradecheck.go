package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/operation"
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=upgradechecks,verbs=get;list;watch;update;delete
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=upgradechecks/status,verbs=update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=upgradechecks/finalizers,verbs=update
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=databases,verbs=delete

// checkFinalizer keeps a rehearsal until its copy is gone.
const checkFinalizer = "isotope.splittingatom.io/rehearsal"

// checkReconciler looks whether a database could be upgraded to another major version, and
// rehearses that on a copy (R-UPG-4). The copy is a database like any other, restored from the
// backups and upgraded in the same way, so what happens to it is what would happen.
type checkReconciler struct {
	client.Client
	live       client.Reader
	engines    engine.Set
	operations operations
}

func (r *checkReconciler) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.UpgradeCheck{}).Complete(r)
}

// Reconcile takes one check to its end.
func (r *checkReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var check v1alpha1.UpgradeCheck
	if err := r.Get(ctx, request.NamespacedName, &check); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	result, err := r.reconcile(ctx, &check)
	if apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) {
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	}
	return result, err
}

func (r *checkReconciler) reconcile(ctx context.Context, check *v1alpha1.UpgradeCheck) (ctrl.Result, error) {
	if !check.DeletionTimestamp.IsZero() {
		return r.delete(ctx, check)
	}
	if check.Status.Phase == v1alpha1.PhaseReady || check.Status.Phase == v1alpha1.PhaseFailed {
		return ctrl.Result{}, r.prune(ctx, check)
	}
	if check.Spec.Rehearse && controllerutil.AddFinalizer(check, checkFinalizer) {
		if err := r.Update(ctx, check); err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
	}
	before := check.Status.DeepCopy()
	found, err := r.look(ctx, check)
	if err != nil {
		found = state{v1alpha1.PhasePending, "Error", err.Error()}
	}
	if check.Spec.Rehearse {
		if err := r.record(ctx, check, found); err != nil {
			return ctrl.Result{}, err
		}
	}
	found.write(&check.Status.Status, check.Generation)
	if !equality.Semantic.DeepEqual(*before, check.Status) {
		if reportErr := r.Status().Update(ctx, check); reportErr != nil {
			return ctrl.Result{}, client.IgnoreNotFound(reportErr)
		}
	}
	if err != nil || found.phase != v1alpha1.PhasePending {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: recheck}, nil
}

// record keeps the operation of a rehearsal.
func (r *checkReconciler) record(ctx context.Context, check *v1alpha1.UpgradeCheck, found state) (err error) {
	name := operation.Name(check, "rehearsal")
	check.Status.LastOperation, err = r.operations.record(ctx, check.Namespace, name, check.Spec.Database, operation.RequestOf(check, name, true, v1alpha1.OperationUpgradeRehearsal), func(s *v1alpha1.OperationStatus) {
		switch found.phase {
		case v1alpha1.PhaseReady:
			finish(s, v1alpha1.OperationSucceeded, found.message)
		case v1alpha1.PhaseFailed:
			finish(s, v1alpha1.OperationFailed, found.message)
		default:
			step(s, found.reason, found.message)
		}
	})
	return err
}

func (r *checkReconciler) look(ctx context.Context, check *v1alpha1.UpgradeCheck) (state, error) {
	if check.Status.CheckedAt == nil {
		var db v1alpha1.Database
		if err := r.Get(ctx, client.ObjectKey{Namespace: check.Namespace, Name: check.Spec.Database}, &db); apierrors.IsNotFound(err) {
			return state{v1alpha1.PhaseFailed, "NoDatabase", fmt.Sprintf("There is no database %q.", check.Spec.Database)}, nil
		} else if err != nil {
			return state{}, err
		}
		e, err := r.engines.For(&db)
		if err != nil {
			return state{}, err
		}
		blockers, err := e.CheckUpgrade(ctx, r.Client, &db, check.Spec.Version)
		if err != nil {
			return state{}, err
		}
		now := metav1.Now()
		check.Status.From, check.Status.Blockers, check.Status.CheckedAt = db.Status.Version, blockers, &now
		if len(blockers) > 0 {
			return state{v1alpha1.PhaseFailed, "Blocked", fmt.Sprintf("The database cannot be upgraded to Postgres %s: %s.", check.Spec.Version, strings.Join(blockers, "; "))}, nil
		}
	}
	if !check.Spec.Rehearse {
		return state{v1alpha1.PhaseReady, "Passed", fmt.Sprintf("Nothing was found that stands in the way of an upgrade to Postgres %s. A rehearsal finds the rest, and says how long it takes.", check.Spec.Version)}, nil
	}
	return r.rehearse(ctx, check)
}

// copyOf is the name of the copy, and of the restore that makes it.
func copyOf(check *v1alpha1.UpgradeCheck) string {
	return "rehearsal-" + string(check.UID)[:min(8, len(check.UID))]
}

func (r *checkReconciler) rehearse(ctx context.Context, check *v1alpha1.UpgradeCheck) (state, error) {
	if check.Status.Rehearsal == nil {
		check.Status.Rehearsal = &v1alpha1.RehearsalStatus{}
	}
	outcome := check.Status.Rehearsal
	conclude := func(phase v1alpha1.OperationPhase, message string) state {
		outcome.Outcome, outcome.Message = phase, message
		return state{v1alpha1.PhasePending, "Removing", "The copy is being removed."}
	}
	key := client.ObjectKey{Namespace: check.Namespace, Name: copyOf(check)}
	// From the API server itself, because it may have been made or changed a moment ago.
	var db v1alpha1.Database
	err := r.live.Get(ctx, key, &db)
	if client.IgnoreNotFound(err) != nil {
		return state{}, err
	}
	there := err == nil
	if outcome.Outcome != "" {
		if there {
			return conclude(outcome.Outcome, outcome.Message), r.remove(ctx, &db, check)
		}
		if outcome.Outcome == v1alpha1.OperationFailed {
			return state{v1alpha1.PhaseFailed, "RehearsalFailed", outcome.Message}, nil
		}
		return state{v1alpha1.PhaseReady, "Rehearsed", fmt.Sprintf("A copy of the database was upgraded to Postgres %s and did not serve for %s. The database itself was not touched.",
			check.Spec.Version, time.Duration(outcome.OutageSeconds)*time.Second)}, nil
	}

	var making v1alpha1.Restore
	if err := r.live.Get(ctx, key, &making); apierrors.IsNotFound(err) {
		return r.copy(ctx, check, key)
	} else if err != nil {
		return state{}, err
	}
	switch {
	case making.Status.Phase == v1alpha1.PhaseFailed:
		return conclude(v1alpha1.OperationFailed, "The copy could not be made: "+saysOf(making.Status.Status)), nil
	case making.Status.Phase != v1alpha1.PhaseReady:
		return state{v1alpha1.PhasePending, "Copying", "A copy of the database is being made from its backups."}, nil
	case !there || !db.DeletionTimestamp.IsZero():
		return conclude(v1alpha1.OperationFailed, "The copy was deleted before the rehearsal was over."), nil
	}

	upgrading := state{v1alpha1.PhasePending, "Upgrading", fmt.Sprintf("The copy is being upgraded to Postgres %s.", check.Spec.Version)}
	last := db.Status.LastOperation
	if db.Spec.Postgres.Version != check.Spec.Version {
		if operation.Busy(&db, time.Now()) != "" {
			return upgrading, nil
		}
		wanted := db.DeepCopy()
		wanted.Spec.Postgres.Version = check.Spec.Version
		operation.Stamp(wanted, operation.Request{Operation: operation.Change(&db, db.Generation+1), Type: v1alpha1.OperationMajorUpgrade, Requester: v1alpha1.Requester{Kind: "system", Name: "Upgrade rehearsal"}})
		if err := r.Patch(ctx, wanted, locked(&db)); apierrors.IsInvalid(err) || apierrors.IsForbidden(err) {
			return conclude(v1alpha1.OperationFailed, refusal(err)), nil
		} else if err != nil {
			return state{}, err
		}
		return upgrading, nil
	}
	if last == nil || last.Name != operation.Change(&db, db.Generation) || !operation.Finished(last.Phase) {
		return upgrading, nil
	}
	if last.Phase == v1alpha1.OperationFailed {
		return conclude(v1alpha1.OperationFailed, last.Message), nil
	}
	if u := db.Status.MajorUpgrade; u != nil && u.ServingAt != nil && u.StoppedAt != nil {
		outcome.OutageSeconds = int64(u.ServingAt.Sub(u.StoppedAt.Time).Round(time.Second) / time.Second)
	}
	return conclude(v1alpha1.OperationSucceeded, ""), nil
}

// copy asks for the copy. It has one server, whatever the database has: the others are made anew
// after an upgrade, while the first serves.
func (r *checkReconciler) copy(ctx context.Context, check *v1alpha1.UpgradeCheck, key client.ObjectKey) (state, error) {
	var db v1alpha1.Database
	if err := r.Get(ctx, client.ObjectKey{Namespace: check.Namespace, Name: check.Spec.Database}, &db); client.IgnoreNotFound(err) != nil {
		return state{}, err
	} else if err == nil && (db.Status.Recovery == nil || db.Status.Recovery.EarliestPoint == nil) {
		return state{v1alpha1.PhasePending, "WaitingForBackup", "The copy is made from the first backup of the database, which is not complete yet."}, nil
	}
	making := &v1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace, Annotations: map[string]string{v1alpha1.AnnotationRehearsal: check.Name},
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(check, v1alpha1.GroupVersion.WithKind("UpgradeCheck"))}},
		Spec: v1alpha1.RestoreSpec{Source: v1alpha1.RestoreSource{Database: check.Spec.Database}, Target: v1alpha1.RestoreTarget{Name: key.Name, Shape: "single"}}}
	operation.StampNew(making, v1alpha1.OperationRestore, v1alpha1.Requester{Kind: "system", Name: "Upgrade rehearsal"})
	if err := r.Create(ctx, making); apierrors.IsInvalid(err) || apierrors.IsForbidden(err) {
		check.Status.Rehearsal.Outcome, check.Status.Rehearsal.Message = v1alpha1.OperationFailed, "The copy could not be made: "+refusal(err)
		return state{v1alpha1.PhasePending, "Removing", "The copy could not be made."}, nil
	} else if err != nil {
		return state{}, err
	}
	return state{v1alpha1.PhasePending, "Copying", "A copy of the database is being made from its backups."}, nil
}

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=restores,verbs=delete

// remove deletes the copy, and nothing else that has come to have its name.
func (r *checkReconciler) remove(ctx context.Context, db *v1alpha1.Database, check *v1alpha1.UpgradeCheck) error {
	if db.Annotations[v1alpha1.AnnotationRehearsal] != check.Name || !db.DeletionTimestamp.IsZero() {
		return nil
	}
	return client.IgnoreNotFound(r.Delete(ctx, db, client.Preconditions{UID: &db.UID}))
}

func (r *checkReconciler) delete(ctx context.Context, check *v1alpha1.UpgradeCheck) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(check, checkFinalizer) {
		return ctrl.Result{}, nil
	}
	if last := check.Status.LastOperation; last != nil && !operation.Finished(last.Phase) {
		if err := r.record(ctx, check, state{v1alpha1.PhaseFailed, "Deleted", "The rehearsal was ended before it was over."}); err != nil {
			return ctrl.Result{}, err
		}
	}
	key := client.ObjectKey{Namespace: check.Namespace, Name: copyOf(check)}
	// Without the restore nothing makes the copy any more.
	if err := r.Delete(ctx, &v1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}}); client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, err
	}
	var db v1alpha1.Database
	if err := r.live.Get(ctx, key, &db); err == nil && db.Annotations[v1alpha1.AnnotationRehearsal] == check.Name {
		return ctrl.Result{RequeueAfter: recheck}, r.remove(ctx, &db, check)
	} else if client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, err
	}
	controllerutil.RemoveFinalizer(check, checkFinalizer)
	return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, check))
}

// prune removes the checks that a later one of the same kind has taken the place of.
func (r *checkReconciler) prune(ctx context.Context, check *v1alpha1.UpgradeCheck) error {
	var all v1alpha1.UpgradeCheckList
	if err := r.List(ctx, &all, client.InNamespace(check.Namespace)); err != nil {
		return err
	}
	for i := range all.Items {
		other := &all.Items[i]
		if other.Spec.Database != check.Spec.Database || other.Spec.Rehearse != check.Spec.Rehearse || !later(check, other) ||
			other.Status.Phase != v1alpha1.PhaseReady && other.Status.Phase != v1alpha1.PhaseFailed {
			continue
		}
		if err := r.Delete(ctx, other); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

// later says whether one was made after the other. Kubernetes knows the time to the second, and then
// it does not matter which.
func later(one, other *v1alpha1.UpgradeCheck) bool {
	if one.CreationTimestamp.Equal(&other.CreationTimestamp) {
		return one.UID > other.UID
	}
	return other.CreationTimestamp.Before(&one.CreationTimestamp)
}

func saysOf(s v1alpha1.Status) string {
	for _, c := range s.Conditions {
		if c.Type == v1alpha1.ConditionReady {
			return c.Message
		}
	}
	return ""
}
