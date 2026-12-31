package controller

import (
	"context"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/settings"
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=platformsettings,verbs=get;list;watch;create
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=platformsettings/status,verbs=update;patch

// settingsReconciler says in the status which limits are in force. The API server and the console
// read them there, because they do not know what Isotope was installed with.
type settingsReconciler struct {
	client.Client
	defaults v1alpha1.PlatformSettingsSpec
}

func (r *settingsReconciler) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.PlatformSettings{}).Complete(r)
}

// Reconcile writes the status.
func (r *settingsReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var found v1alpha1.PlatformSettings
	if err := r.Get(ctx, request.NamespacedName, &found); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	before := found.Status.DeepCopy()
	found.Status.InForce = settings.Fill(*found.Spec.DeepCopy(), r.defaults)
	state{v1alpha1.PhaseReady, "Ready", "The limits are in force."}.write(&found.Status.Status, found.Generation)
	if equality.Semantic.DeepEqual(before, &found.Status) {
		return ctrl.Result{}, nil
	}
	err := r.Status().Update(ctx, &found)
	if apierrors.IsConflict(err) {
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	}
	return ctrl.Result{}, client.IgnoreNotFound(err)
}

// everyone brings all resources of a kind up again when the limits change. list is an empty list
// of that kind.
func everyone(reader client.Reader, list client.ObjectList) handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []ctrl.Request {
		all := list.DeepCopyObject().(client.ObjectList)
		if err := reader.List(ctx, all); err != nil {
			return nil
		}
		var requests []ctrl.Request
		_ = meta.EachListItem(all, func(item runtime.Object) error {
			requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(item.(client.Object))})
			return nil
		})
		return requests
	})
}
