package controller

import (
	"context"
	"fmt"
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/operation"
)

const backupFinalizer = "isotope.splittingatom.io/backup"

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=backups,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=backups/status,verbs=update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=backups/finalizers,verbs=update

// backupReconciler takes named backups and gives them up when they are deleted. They do not
// belong to their database, and outlast it.
type backupReconciler struct {
	client.Client
	engines    engine.Set
	stores     stores
	operations operations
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
	if waits, err := r.waits(ctx, &b); err != nil {
		return ctrl.Result{}, err
	} else if waits != "" {
		if err := r.follow(ctx, &b, func(s *v1alpha1.OperationStatus) { s.Phase, s.Message = v1alpha1.OperationPending, waits }); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: recheck}, r.report(ctx, &b, state{v1alpha1.PhasePending, "Waiting", waits})
	}
	seen, err := r.take(ctx, &b)
	if err != nil {
		// It is tried again, and the message says why that takes so long.
		if err := r.follow(ctx, &b, func(s *v1alpha1.OperationStatus) { step(s, "BackingUp", err.Error()) }); err != nil {
			return ctrl.Result{}, err
		}
		if reportErr := r.report(ctx, &b, state{v1alpha1.PhasePending, "Error", err.Error()}); apierrors.IsConflict(reportErr) {
			return ctrl.Result{}, reportErr
		}
		return ctrl.Result{}, err
	}
	b.Status.Path, b.Status.ID, b.Status.Version, b.Status.Size, b.Status.CompletedAt = seen.Path, seen.ID, seen.Version, seen.Size, seen.CompletedAt
	if err := r.follow(ctx, &b, func(s *v1alpha1.OperationStatus) {
		switch seen.Phase {
		case v1alpha1.PhaseReady:
			finish(s, v1alpha1.OperationSucceeded, seen.Message)
		case v1alpha1.PhaseFailed:
			finish(s, v1alpha1.OperationFailed, seen.Message)
		default:
			step(s, "BackingUp", seen.Message)
		}
	}); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.report(ctx, &b, state{seen.Phase, seen.Reason, seen.Message}); err != nil {
		return ctrl.Result{}, err
	}
	if seen.Phase == v1alpha1.PhasePending {
		return ctrl.Result{RequeueAfter: recheck}, nil
	}
	return ctrl.Result{}, nil
}

// waits says what a backup that has not started waits for, or nothing.
func (r *backupReconciler) waits(ctx context.Context, b *v1alpha1.Backup) (string, error) {
	if last := b.Status.LastOperation; last != nil && last.Phase == v1alpha1.OperationRunning {
		return "", nil
	}
	var db v1alpha1.Database
	if err := r.Get(ctx, client.ObjectKey{Namespace: b.Namespace, Name: b.Spec.Database}, &db); err != nil || operation.Busy(&db, time.Now()) == "" {
		return "", client.IgnoreNotFound(err)
	}
	return "The backup starts when the operation that is running on the database has finished.", nil
}

func (r *backupReconciler) follow(ctx context.Context, b *v1alpha1.Backup, change func(*v1alpha1.OperationStatus)) (err error) {
	name := operation.Name(b, operation.Backup)
	b.Status.LastOperation, err = r.operations.record(ctx, b.Namespace, name, b.Spec.Database, operation.RequestOf(b, name, true, v1alpha1.OperationBackup), change)
	return err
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
	if b.Status.Settings == nil {
		b.Status.Settings = db.Spec.DeepCopy()
	}
	return e.Backup(ctx, r.Client, &db, b, store)
}

func (r *backupReconciler) delete(ctx context.Context, b *v1alpha1.Backup) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(b, backupFinalizer) {
		return ctrl.Result{}, nil
	}
	if last := b.Status.LastOperation; last != nil && !operation.Finished(last.Phase) {
		if err := r.follow(ctx, b, func(s *v1alpha1.OperationStatus) {
			finish(s, v1alpha1.OperationFailed, "The backup was deleted before it was complete.")
		}); err != nil {
			return ctrl.Result{}, err
		}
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
	if name, err := restoring(ctx, r.stores.live, b.Namespace, b.Status.Path); err != nil {
		return err
	} else if name != "" {
		return fmt.Errorf("the database %q is being restored from there", name)
	}
	inUse, err := r.inUse(ctx, e, b, store)
	if err != nil {
		return err
	}
	return e.DeleteBackup(ctx, b, store, inUse)
}

// inUse says whether the database of a backup is there, or was deleted and can be restored.
func (r *backupReconciler) inUse(ctx context.Context, e engine.Engine, b *v1alpha1.Backup, store engine.Store) (bool, error) {
	key := client.ObjectKey{Namespace: b.Namespace, Name: b.Spec.Database}
	var db v1alpha1.Database
	if err := r.Get(ctx, key, &db); err == nil && e.BackupPath(&db, store) == b.Status.Path {
		return true, nil
	} else if client.IgnoreNotFound(err) != nil {
		return false, err
	}
	var deleted v1alpha1.DeletedDatabaseList
	err := r.List(ctx, &deleted, client.InNamespace(b.Namespace))
	return slices.ContainsFunc(deleted.Items, func(d v1alpha1.DeletedDatabase) bool { return d.Spec.Path == b.Status.Path }), err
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
