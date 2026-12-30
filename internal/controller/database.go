package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=databases,verbs=get;list;watch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=databases/status,verbs=update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=databases/finalizers,verbs=update

// recoveryEvery is how often to look what a database could be restored to.
const recoveryEvery = time.Minute

// databaseReconciler has the engine of each database run it. What the engine creates belongs
// to the Database and goes with it.
type databaseReconciler struct {
	client.Client
	engines engine.Set
	stores  stores
}

func (r *databaseReconciler) setup(manager ctrl.Manager) error {
	builder := ctrl.NewControllerManagedBy(manager).For(&v1alpha1.Database{})
	for _, e := range r.engines.All() {
		for _, kind := range e.Owns() {
			builder = builder.Owns(kind)
		}
	}
	return builder.Complete(r)
}

// Reconcile makes one database what it asks to be.
func (r *databaseReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var db v1alpha1.Database
	if err := r.Get(ctx, request.NamespacedName, &db); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !db.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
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
	state{seen.Phase, seen.Reason, seen.Message}.write(&db.Status.Status, db.Generation)
	db.Status.Version, db.Status.Instances, db.Status.ReadyInstances = seen.Version, seen.Instances, seen.ReadyInstances
	if seen.Recovery != nil {
		db.Status.Recovery = seen.Recovery
	}
	if seen.Endpoints != nil {
		db.Status.Endpoints = seen.Endpoints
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
	return e.Reconcile(ctx, r.Client, db, preset.Spec, store)
}
