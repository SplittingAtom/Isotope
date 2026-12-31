package controller

import (
	"context"

	networkingv1 "k8s.io/api/networking/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

// networkReconciler lets the namespaces that hold a credential for a database get to it, and no
// others. It is apart from the databaseReconciler, which can be busy with a database for a while.
type networkReconciler struct {
	client.Client
	engines engine.Set
}

func (r *networkReconciler) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).Named("network").
		For(&v1alpha1.Database{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Watches(&v1alpha1.Credential{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []ctrl.Request {
			cred, ok := o.(*v1alpha1.Credential)
			if !ok || cred.Spec.Application == nil {
				return nil
			}
			return []ctrl.Request{{NamespacedName: client.ObjectKey{Namespace: cred.Namespace, Name: cred.Spec.Database}}}
		})).
		Complete(r)
}

// Reconcile guards one database.
func (r *networkReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var db v1alpha1.Database
	if err := r.Get(ctx, request.NamespacedName, &db); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	e, err := r.engines.For(&db)
	if err != nil { // Nothing runs a database of an unknown engine.
		return ctrl.Result{}, nil
	}
	var all v1alpha1.CredentialList
	if err := r.List(ctx, &all, client.InNamespace(db.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	var admitted []string
	for _, cred := range all.Items {
		target := cred.Spec.Application
		if target == nil || cred.Spec.Database != db.Name || !cred.DeletionTimestamp.IsZero() {
			continue
		}
		// One that was refused never got there.
		if cred.Status.Applied == "" && cred.Status.Phase == v1alpha1.PhaseFailed {
			continue
		}
		admitted = append(admitted, target.Namespace)
	}
	return ctrl.Result{}, client.IgnoreNotFound(e.Guard(ctx, r.Client, &db, admitted))
}
