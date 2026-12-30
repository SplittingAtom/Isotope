package controller

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

const backupFinalizer = "isotope.splittingatom.io/backup"

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=backups,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=backups/status,verbs=update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=backups/finalizers,verbs=update

// backupReconciler takes named backups and gives them up when they are deleted. They do not
// belong to their database, and outlast it.
type backupReconciler struct {
	client.Client
	engines engine.Set
	stores  stores
}

func (r *backupReconciler) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.Backup{}).Complete(r)
}

// Reconcile takes one backup, once.
func (r *backupReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	result, err := r.reconcile(ctx, request)
	if apierrors.IsConflict(err) {
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	}
	return result, err
}

func (r *backupReconciler) reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var b v1alpha1.Backup
	if err := r.Get(ctx, request.NamespacedName, &b); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !b.DeletionTimestamp.IsZero() {
		return r.delete(ctx, &b)
	}
	if b.Status.Phase == v1alpha1.PhaseReady || b.Status.Phase == v1alpha1.PhaseFailed {
		return ctrl.Result{}, nil
	}
	if controllerutil.AddFinalizer(&b, backupFinalizer) {
		if err := r.Update(ctx, &b); err != nil {
			return ctrl.Result{}, err
		}
	}
	seen, err := r.take(ctx, &b)
	if err != nil {
		// It is tried again, and the message says why that takes so long.
		if reportErr := r.report(ctx, &b, state{v1alpha1.PhasePending, "Error", err.Error()}); apierrors.IsConflict(reportErr) {
			return ctrl.Result{}, reportErr
		}
		return ctrl.Result{}, err
	}
	b.Status.Path, b.Status.ID, b.Status.Version, b.Status.Size, b.Status.CompletedAt = seen.Path, seen.ID, seen.Version, seen.Size, seen.CompletedAt
	if err := r.report(ctx, &b, state{seen.Phase, seen.Reason, seen.Message}); err != nil {
		return ctrl.Result{}, err
	}
	if seen.Phase == v1alpha1.PhasePending {
		return ctrl.Result{RequeueAfter: recheck}, nil
	}
	return ctrl.Result{}, nil
}

func (r *backupReconciler) take(ctx context.Context, b *v1alpha1.Backup) (engine.ObservedBackup, error) {
	failed := func(reason, message string) (engine.ObservedBackup, error) {
		return engine.ObservedBackup{Phase: v1alpha1.PhaseFailed, Reason: reason, Message: message}, nil
	}
	var db v1alpha1.Database
	if err := r.Get(ctx, client.ObjectKey{Namespace: b.Namespace, Name: b.Spec.Database}, &db); apierrors.IsNotFound(err) {
		return failed("NoDatabase", fmt.Sprintf("There is no database %q to back up.", b.Spec.Database))
	} else if err != nil {
		return engine.ObservedBackup{}, err
	}
	store, problem, err := r.stores.of(ctx, b.Namespace)
	if err != nil {
		return engine.ObservedBackup{}, err
	}
	if problem != "" {
		return failed("NoObjectStore", "There is nowhere to put the backup: "+problem+".")
	}
	e, err := r.engines.For(&db)
	if err != nil {
		return engine.ObservedBackup{}, err
	}
	b.Status.Engine = e.Name()
	return e.Backup(ctx, r.Client, &db, b, store)
}

func (r *backupReconciler) delete(ctx context.Context, b *v1alpha1.Backup) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(b, backupFinalizer) {
		return ctrl.Result{}, nil
	}
	if b.Status.ID != "" {
		if err := r.giveUp(ctx, b); err != nil {
			if reportErr := r.report(ctx, b, state{v1alpha1.PhaseDeleting, "Error", "The backup is still in the object store: " + err.Error() + "."}); reportErr != nil {
				return ctrl.Result{}, reportErr
			}
			return ctrl.Result{}, err
		}
	}
	controllerutil.RemoveFinalizer(b, backupFinalizer)
	return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, b))
}

func (r *backupReconciler) giveUp(ctx context.Context, b *v1alpha1.Backup) error {
	e, err := r.engines.Named(b.Status.Engine)
	if err != nil {
		return err
	}
	store, problem, err := r.stores.of(ctx, b.Namespace)
	if err != nil {
		return err
	}
	if problem != "" {
		return fmt.Errorf("it cannot be reached, because %s", problem)
	}
	return e.DeleteBackup(ctx, r.Client, b, store)
}

func (r *backupReconciler) report(ctx context.Context, b *v1alpha1.Backup, found state) error {
	found.write(&b.Status.Status, b.Generation)
	var now v1alpha1.Backup
	if err := r.Get(ctx, client.ObjectKeyFromObject(b), &now); err != nil {
		return client.IgnoreNotFound(err)
	}
	if equality.Semantic.DeepEqual(now.Status, b.Status) {
		return nil
	}
	return client.IgnoreNotFound(r.Status().Update(ctx, b))
}
