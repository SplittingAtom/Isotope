package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/objectstore"
)

const (
	// storeEvery and brokenStoreEvery are how often a store is tested.
	storeEvery       = 5 * time.Minute
	brokenStoreEvery = 15 * time.Second
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=objectstores,verbs=get;list;watch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=objectstores/status,verbs=update;patch

// stores finds and opens the object stores of projects.
type stores struct {
	reader, live client.Reader
	namespace    string
	open         objectstore.Opener
}

// of returns the store of the project that owns a namespace, or says what is missing.
func (s stores) of(ctx context.Context, namespace string) (engine.Store, string, error) {
	var owner corev1.Namespace
	if err := s.reader.Get(ctx, client.ObjectKey{Name: namespace}, &owner); err != nil {
		return engine.Store{}, "", err
	}
	name := owner.Labels[LabelProject]
	var p v1alpha1.Project
	if err := s.reader.Get(ctx, client.ObjectKey{Name: name}, &p); apierrors.IsNotFound(err) || name == "" {
		return engine.Store{}, fmt.Sprintf("the namespace %q does not belong to a project", namespace), nil
	} else if err != nil {
		return engine.Store{}, "", err
	}
	if p.Spec.ObjectStore == "" {
		return engine.Store{}, fmt.Sprintf("project %q has no object store", name), nil
	}
	var store v1alpha1.ObjectStore
	if err := s.reader.Get(ctx, client.ObjectKey{Name: p.Spec.ObjectStore}, &store); apierrors.IsNotFound(err) {
		return engine.Store{}, fmt.Sprintf("there is no object store %q", p.Spec.ObjectStore), nil
	} else if err != nil {
		return engine.Store{}, "", err
	}
	keys, err := objectstore.KeysOf(ctx, s.live, s.namespace, store.Spec)
	if apierrors.IsNotFound(err) {
		return engine.Store{}, fmt.Sprintf("the object store %q has no keys", store.Name), nil
	}
	return engine.Store{Project: name, Spec: store.Spec, Contents: s.open(store.Spec, keys)}, "", err
}

// storeReconciler tests every object store, again and again.
type storeReconciler struct {
	client.Client
	stores stores
}

func (r *storeReconciler) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).
		// Not its own reports.
		For(&v1alpha1.ObjectStore{}, builder.WithPredicates(predicate.Or(predicate.GenerationChangedPredicate{}, predicate.AnnotationChangedPredicate{}))).
		Complete(r)
}

// Reconcile tests one store.
func (r *storeReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var store v1alpha1.ObjectStore
	if err := r.Get(ctx, request.NamespacedName, &store); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	found, again := state{v1alpha1.PhaseReady, "Ready", "The store can be written to, read and deleted from."}, storeEvery
	keys, err := objectstore.KeysOf(ctx, r.stores.live, r.stores.namespace, store.Spec)
	switch {
	case apierrors.IsNotFound(err):
		found = state{v1alpha1.PhaseFailed, "NoKeys", "The store has no keys. Register it with its keys, and Isotope keeps them."}
	case err != nil:
		return ctrl.Result{}, err
	default:
		if err := objectstore.Test(ctx, r.stores.open(store.Spec, keys), store.Spec); err != nil {
			found = state{v1alpha1.PhaseFailed, "NotWorking", "The connection test failed: " + err.Error() + "."}
		} else {
			now := metav1.Now()
			store.Status.TestedAt = &now
		}
	}
	if found.phase != v1alpha1.PhaseReady {
		again = brokenStoreEvery
	}
	found.write(&store.Status.Status, store.Generation)
	err = r.Status().Update(ctx, &store)
	if apierrors.IsConflict(err) {
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	}
	return ctrl.Result{RequeueAfter: again}, client.IgnoreNotFound(err)
}
