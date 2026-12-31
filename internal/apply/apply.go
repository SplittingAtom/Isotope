// Package apply writes what Isotope makes for one of its resources, by server-side apply.
package apply

import (
	"context"
	"maps"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// fieldOwner marks what Isotope set. The rest is somebody else's, such as an operator's.
const fieldOwner = client.FieldOwner("isotope")

// Labels are those given, and that it is Isotope's.
func Labels(labels map[string]string) map[string]string {
	all := map[string]string{"app.kubernetes.io/managed-by": "isotope"}
	maps.Copy(all, labels)
	return all
}

// Object sets the fields given, and takes away those Isotope set before and does not now. It
// leaves the fields of others alone. The object goes when its owner does.
func Object(ctx context.Context, c client.Client, owner, object client.Object, labels map[string]string) error {
	object.SetLabels(Labels(labels))
	if err := controllerutil.SetControllerReference(owner, object, c.Scheme()); err != nil {
		return err
	}
	gvk, err := apiutil.GVKForObject(object, c.Scheme())
	if err != nil {
		return err
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(object)
	if err != nil {
		return err
	}
	u := &unstructured.Unstructured{Object: content}
	u.SetGroupVersionKind(gvk)
	unstructured.RemoveNestedField(u.Object, "status")
	unstructured.RemoveNestedField(u.Object, "metadata", "creationTimestamp")
	return c.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), fieldOwner, client.ForceOwnership)
}
