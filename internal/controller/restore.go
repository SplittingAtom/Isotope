package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/invalid"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/restore"
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=restores,verbs=get;list;watch;create
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=restores/status,verbs=update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=databases,verbs=create

// annotationRestore is the UID of the restore that made a database.
const annotationRestore = "isotope.splittingatom.io/restore"

// annotationRestoredTo is the time that database starts from.
const annotationRestoredTo = "isotope.splittingatom.io/restored-to"

// restoreReconciler makes the new database of a restore, and says how far it is.
type restoreReconciler struct {
	client.Client
	engines engine.Set
	stores  stores
}

func (r *restoreReconciler) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.Restore{}).Complete(r)
}

// Reconcile follows one restore to its end.
func (r *restoreReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var asked v1alpha1.Restore
	if err := r.Get(ctx, request.NamespacedName, &asked); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if asked.Status.Phase == v1alpha1.PhaseReady || asked.Status.Phase == v1alpha1.PhaseFailed || !asked.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	before := asked.Status.DeepCopy()
	found, err := r.restore(ctx, &asked)
	if refusal := (*invalid.Error)(nil); errors.As(err, &refusal) {
		found, err = state{v1alpha1.PhaseFailed, "Refused", refusal.Message}, nil
	}
	if err != nil {
		found = state{v1alpha1.PhasePending, "Error", err.Error()}
	}
	found.write(&asked.Status.Status, asked.Generation)
	if !equality.Semantic.DeepEqual(*before, asked.Status) {
		if reportErr := r.Status().Update(ctx, &asked); apierrors.IsConflict(reportErr) {
			return ctrl.Result{RequeueAfter: conflictRetry}, nil
		} else if client.IgnoreNotFound(reportErr) != nil {
			return ctrl.Result{}, reportErr
		}
	}
	if err != nil || found.phase != v1alpha1.PhasePending {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: recheck}, nil
}

func (r *restoreReconciler) restore(ctx context.Context, asked *v1alpha1.Restore) (state, error) {
	target := asked.Spec.Target.Name
	var db v1alpha1.Database
	// From the API server itself, because it may have been made a moment ago.
	err := r.stores.live.Get(ctx, client.ObjectKey{Namespace: asked.Namespace, Name: target}, &db)
	if client.IgnoreNotFound(err) != nil {
		return state{}, err
	}
	if err == nil {
		return follow(asked, &db), nil
	}
	if asked.Status.RestoredTo != nil {
		return state{v1alpha1.PhaseFailed, "Deleted", fmt.Sprintf("The database %q was deleted before it was restored.", target)}, nil
	}
	store, problem, err := r.stores.of(ctx, asked.Namespace)
	if err != nil {
		return state{}, err
	}
	if problem != "" {
		return state{v1alpha1.PhaseFailed, "NoObjectStore", "The backups cannot be read: " + problem + "."}, nil
	}
	plan, err := restore.For(ctx, r.stores.live, r.engines, store, asked, time.Now())
	if err != nil {
		return state{}, err
	}
	to := plan.Latest
	if plan.Running != nil {
		e, err := r.engines.For(plan.Running)
		if err != nil {
			return state{}, err
		}
		wanted := asked.Spec.Source.PointInTime
		// What the source has written up to now, and something after the time that was asked for,
		// because a restore can stop only between two changes.
		marked, err := e.Mark(ctx, r.Client, plan.Running, true)
		switch {
		case err == nil && (wanted == nil || !marked.Before(wanted.Time)):
			to = &metav1.Time{Time: marked}
		case wanted != nil && (plan.Latest == nil || plan.Latest.Before(wanted)):
			// A source that does not answer can only be restored to what it has backed up.
			return state{v1alpha1.PhasePending, "WaitingForSource", fmt.Sprintf("The database %q does not say that its changes up to that time are backed up. It is asked again.", asked.Spec.Source.Database)}, nil
		}
	}
	if wanted := asked.Spec.Source.PointInTime; wanted != nil {
		to = wanted
	}
	request := operation.RequestOf(asked, "", true, v1alpha1.OperationRestore)
	operation.StampNew(plan.Target, v1alpha1.OperationRestore, request.Requester)
	for _, name := range []string{v1alpha1.AnnotationCreatedBy, v1alpha1.AnnotationCreatedByName} {
		if value := asked.Annotations[name]; value != "" {
			metav1.SetMetaDataAnnotation(&plan.Target.ObjectMeta, name, value)
		}
	}
	metav1.SetMetaDataAnnotation(&plan.Target.ObjectMeta, annotationRestore, string(asked.UID))
	if check := asked.Annotations[v1alpha1.AnnotationRehearsal]; check != "" {
		// It is there for an hour at most, and nobody restores it.
		off := false
		metav1.SetMetaDataAnnotation(&plan.Target.ObjectMeta, v1alpha1.AnnotationRehearsal, check)
		plan.Target.Spec.DeletionProtection, plan.Target.Spec.Backup.RetentionDays, plan.Target.Spec.ReadReplicas = &off, 1, 0
	}
	if to != nil {
		metav1.SetMetaDataAnnotation(&plan.Target.ObjectMeta, annotationRestoredTo, to.UTC().Format(time.RFC3339))
	}
	if err := r.Create(ctx, plan.Target); apierrors.IsInvalid(err) || apierrors.IsForbidden(err) || apierrors.IsBadRequest(err) {
		return state{v1alpha1.PhaseFailed, "Refused", err.Error()}, nil
	} else if err != nil {
		return state{}, err
	}
	asked.Status.RestoredTo = to
	return state{v1alpha1.PhasePending, "Restoring", "The database is being restored."}, nil
}

// follow says how far the new database is.
func follow(asked *v1alpha1.Restore, db *v1alpha1.Database) state {
	if db.Annotations[annotationRestore] != string(asked.UID) {
		return state{v1alpha1.PhaseFailed, "NameTaken", fmt.Sprintf("There is already a database %q. A restore makes a new one, so give another name.", db.Name)}
	}
	if to, err := time.Parse(time.RFC3339, db.Annotations[annotationRestoredTo]); err == nil {
		asked.Status.RestoredTo = &metav1.Time{Time: to}
	}
	last := db.Status.LastOperation
	switch {
	case !db.DeletionTimestamp.IsZero():
		return state{v1alpha1.PhaseFailed, "Deleted", fmt.Sprintf("The database %q was deleted before it was restored.", db.Name)}
	case last != nil && last.Phase == v1alpha1.OperationFailed:
		return state{v1alpha1.PhaseFailed, "Failed", last.Message}
	case db.Status.Phase == v1alpha1.PhaseReady:
		return state{v1alpha1.PhaseReady, "Restored", fmt.Sprintf("The database %q is restored.", db.Name)}
	}
	return state{v1alpha1.PhasePending, "Restoring", "The database is being restored."}
}

// restoring names a database that is being made from a folder of backups, or nothing. Those
// backups have to stay until it is there.
func restoring(ctx context.Context, reader client.Reader, namespace, path string) (string, error) {
	var databases v1alpha1.DatabaseList
	if err := reader.List(ctx, &databases, client.InNamespace(namespace)); err != nil {
		return "", err
	}
	for i := range databases.Items {
		db := &databases.Items[i]
		if o := db.Spec.Origin; o == nil || o.Path != path || !db.DeletionTimestamp.IsZero() {
			continue
		}
		if last := db.Status.LastOperation; last == nil || last.Type == v1alpha1.OperationRestore && !operation.Finished(last.Phase) {
			return db.Name, nil
		}
	}
	return "", nil
}
