package controller

import (
	"context"
	"fmt"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/settings"
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=databases,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=databases/status,verbs=update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=databases/finalizers,verbs=update

// databaseFinalizer keeps a database until it has ended and its operation says so.
const databaseFinalizer = "isotope.splittingatom.io/database"

// recoveryEvery is how often to look what a database could be restored to.
const recoveryEvery = time.Minute

// databaseReconciler has the engine of each database run it. What the engine creates belongs
// to the Database and goes with it.
type databaseReconciler struct {
	client.Client
	engines    engine.Set
	stores     stores
	operations operations
	settings   settings.Source
	// clock is for tests.
	clock func() time.Time
	// reader is the API server.
	reader rbacv1.Subject
}

func (r *databaseReconciler) setup(manager ctrl.Manager) error {
	b := ctrl.NewControllerManagedBy(manager).For(&v1alpha1.Database{}).
		Watches(&v1alpha1.PlatformSettings{}, everyone(r, &v1alpha1.DatabaseList{}), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1alpha1.PostgresCatalog{}, everyone(r, &v1alpha1.DatabaseList{}), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1alpha1.ComputePreset{}, everyone(r, &v1alpha1.DatabaseList{}), builder.WithPredicates(predicate.GenerationChangedPredicate{}))
	for _, e := range r.engines.All() {
		for _, kind := range e.Owns() {
			b = b.Owns(kind)
		}
	}
	return b.Complete(r)
}

// Reconcile makes one database what it asks to be.
func (r *databaseReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var db v1alpha1.Database
	if err := r.Get(ctx, request.NamespacedName, &db); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !db.DeletionTimestamp.IsZero() {
		err := r.delete(ctx, &db)
		if apierrors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: conflictRetry}, nil
		}
		return ctrl.Result{RequeueAfter: recheck}, err
	}
	// A patch, because an update can write an amount in the spec in another way, and that would
	// be a change.
	if found := db.DeepCopy(); controllerutil.AddFinalizer(&db, databaseFinalizer) {
		if err := r.Patch(ctx, &db, locked(found)); apierrors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: conflictRetry}, nil
		} else if err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
	}
	before := db.Status.DeepCopy()
	seen, err := r.run(ctx, &db)
	if apierrors.IsConflict(err) {
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	}
	if err != nil {
		seen = engine.Observed{Phase: v1alpha1.PhaseFailed, Reason: "Error", Message: err.Error(),
			Version: before.Version, Instances: before.Instances, ReadyInstances: before.ReadyInstances, Endpoints: before.Endpoints}
	}
	// Once it has run, a database that is not as asked is changing, and not being made.
	if seen.Phase == v1alpha1.PhasePending && before.Version != "" && before.Phase != v1alpha1.PhasePending {
		seen.Phase = v1alpha1.PhaseChanging
	}
	if keepErr := r.keepEarlier(ctx, &db, seen.Version); keepErr != nil {
		return ctrl.Result{}, keepErr
	}
	if followErr := r.operations.follow(ctx, &db, &seen); apierrors.IsConflict(followErr) || apierrors.IsAlreadyExists(followErr) {
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	} else if followErr != nil {
		return ctrl.Result{}, followErr
	}
	state{seen.Phase, seen.Reason, seen.Message}.write(&db.Status.Status, db.Generation)
	db.Status.Version, db.Status.Instances, db.Status.ReadyInstances = seen.Version, seen.Instances, seen.ReadyInstances
	if seen.Recovery != nil {
		db.Status.Recovery = seen.Recovery
	}
	if b := seen.Backups; b != nil {
		work := metav1.Condition{Type: v1alpha1.ConditionBackups, Status: metav1.ConditionTrue, Reason: "Working", Message: "The database is backed up.", ObservedGeneration: db.Generation}
		if b.Reason != "" {
			work.Status, work.Reason, work.Message = metav1.ConditionFalse, b.Reason, b.Message
		}
		meta.SetStatusCondition(&db.Status.Conditions, work)
	}
	if seen.Endpoints != nil {
		db.Status.Endpoints = seen.Endpoints
	}
	if err == nil {
		noteMajor(&db, seen.MajorUpgrade)
	}
	r.measure(ctx, &db, seen)
	if seen.Phase != v1alpha1.PhaseFailed || seen.Upgrade != nil { // A failure may not know.
		if planErr := r.plan(ctx, &db, seen.Upgrade); planErr != nil && err == nil {
			err = planErr
		}
	}
	if !equality.Semantic.DeepEqual(*before, db.Status) {
		statusErr := r.Status().Update(ctx, &db)
		if apierrors.IsConflict(statusErr) {
			return ctrl.Result{RequeueAfter: conflictRetry}, nil
		}
		if err == nil {
			err = client.IgnoreNotFound(statusErr)
		}
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	generation := db.Generation
	if err := r.goBack(ctx, &db); err != nil {
		return ctrl.Result{}, err
	}
	if db.Generation == generation {
		if err := r.grow(ctx, &db); err != nil {
			return ctrl.Result{}, err
		}
	}
	if db.Generation == generation {
		if err := r.upgrade(ctx, &db); err != nil {
			return ctrl.Result{}, err
		}
	}
	switch seen.Phase {
	case v1alpha1.PhaseStopped:
		return ctrl.Result{}, nil
	case v1alpha1.PhaseReady:
		// Nothing tells about a log that reached the store.
		return ctrl.Result{RequeueAfter: recoveryEvery}, nil
	default:
		return ctrl.Result{RequeueAfter: recheck}, nil
	}
}

// delete ends a database, and lets it go when nothing of it runs any more.
func (r *databaseReconciler) delete(ctx context.Context, db *v1alpha1.Database) error {
	if !controllerutil.ContainsFinalizer(db, databaseFinalizer) {
		return nil
	}
	name := operation.Name(db, operation.Delete)
	if db.Status.LastOperation == nil || db.Status.LastOperation.Name != name {
		if err := r.operations.supersede(ctx, db, "The database was deleted before this was finished."); err != nil {
			return err
		}
	}
	record := func(change func(*v1alpha1.OperationStatus)) (err error) {
		db.Status.LastOperation, err = r.operations.record(ctx, db.Namespace, name, db.Name, operation.RequestOf(db, name, false, v1alpha1.OperationDelete), change)
		return err
	}
	deleting := state{v1alpha1.PhaseDeleting, "Deleting", "The database is being deleted. Its backups are kept."}
	if err := record(func(s *v1alpha1.OperationStatus) {
		if s.StartedAt == nil {
			step(s, "Preserving", "The database is being stopped, so that its last changes are in its backups.")
		}
	}); err != nil {
		return err
	}
	if db.Status.Phase != v1alpha1.PhaseDeleting {
		deleting.write(&db.Status.Status, db.Generation)
		if err := r.Status().Update(ctx, db); err != nil {
			return client.IgnoreNotFound(err)
		}
	}
	if db.Annotations[v1alpha1.AnnotationRehearsal] != "" {
		if gone, err := r.discard(ctx, db); err != nil || !gone {
			return err
		}
	} else if e, err := r.engines.For(db); err == nil { // Nothing runs a database of an unknown engine.
		store, problem, err := r.stores.of(ctx, db.Namespace)
		if err != nil {
			return err
		}
		waits := "The database cannot be backed up a last time: " + problem + "."
		if problem == "" {
			var points *v1alpha1.RecoveryStatus
			if points, waits, err = e.Preserve(ctx, r.Client, db, store); err != nil {
				return err
			}
			if waits == "" && !equality.Semantic.DeepEqual(points, db.Status.Recovery) {
				// Written down before anything goes.
				db.Status.Recovery = points
				if err := r.Status().Update(ctx, db); err != nil {
					return client.IgnoreNotFound(err)
				}
			}
		}
		if waits != "" {
			if err := record(func(s *v1alpha1.OperationStatus) { step(s, "Preserving", waits) }); err != nil {
				return err
			}
			before := db.Status.DeepCopy()
			state{v1alpha1.PhaseDeleting, "Preserving", waits}.write(&db.Status.Status, db.Generation)
			if equality.Semantic.DeepEqual(*before, db.Status) {
				return nil
			}
			return client.IgnoreNotFound(r.Status().Update(ctx, db))
		}
		if err := r.remember(ctx, e, db, store); err != nil {
			return err
		}
		if err := record(func(s *v1alpha1.OperationStatus) { step(s, deleting.reason, deleting.message) }); err != nil {
			return err
		}
		gone, err := e.Delete(ctx, r.Client, db)
		if err != nil || !gone {
			return err
		}
	}
	if err := record(func(s *v1alpha1.OperationStatus) {
		finish(s, v1alpha1.OperationSucceeded, "The database is deleted. Its backups are kept.")
	}); err != nil {
		return err
	}
	found := db.DeepCopy()
	controllerutil.RemoveFinalizer(db, databaseFinalizer)
	return client.IgnoreNotFound(r.Patch(ctx, db, locked(found)))
}

// locked is a patch that fails when somebody else wrote since before was read.
func locked(before client.Object) client.Patch {
	return client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
}

func (r *databaseReconciler) run(ctx context.Context, db *v1alpha1.Database) (engine.Observed, error) {
	e, err := r.engines.For(db)
	if err != nil {
		return engine.Observed{Phase: v1alpha1.PhaseFailed, Reason: "UnknownEngine", Message: err.Error()}, nil
	}
	var preset v1alpha1.ComputePreset
	if err := r.Get(ctx, client.ObjectKey{Name: db.Spec.Preset}, &preset); apierrors.IsNotFound(err) {
		return engine.Observed{Phase: v1alpha1.PhaseFailed, Reason: "UnknownPreset",
			Message: fmt.Sprintf("There is no compute preset %q.", db.Spec.Preset), Version: db.Status.Version}, nil
	} else if err != nil {
		return engine.Observed{}, err
	}
	store, problem, err := r.stores.of(ctx, db.Namespace)
	if err != nil {
		return engine.Observed{}, err
	}
	if problem != "" {
		return engine.Observed{Phase: v1alpha1.PhaseFailed, Reason: "NoObjectStore", Message: "Every database is backed up, and this one cannot be: " + problem + ".",
			Version: db.Status.Version, Instances: db.Status.Instances, ReadyInstances: db.Status.ReadyInstances}, nil
	}
	open, err := r.windowOpen(ctx, db)
	if err != nil {
		return engine.Observed{}, err
	}
	if err := r.let(ctx, db, e); err != nil {
		return engine.Observed{}, err
	}
	return e.Reconcile(ctx, r.Client, db, preset.Spec, store, open)
}
