package postgres

import (
	"context"
	"errors"
	"fmt"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// HistoryName is the cluster with the control plane's own Postgres. Its Secret with the
// connection has this name and "-app".
const HistoryName = "isotope-history"

// History is the control plane's own Postgres: a plain cluster and not a Database, so that it is
// in no project and on no list.
type History struct {
	Namespace string
	Instances int32
	Storage   resource.Quantity
	// StorageClass is the cluster's default when empty.
	StorageClass string
}

// ErrNotYet means that the operator is not there yet, or has not made the history database yet.
var ErrNotYet = errors.New("the history database is not there yet")

// Ensure makes the history database what is asked, and returns how to connect to it. The chart
// cannot make it: nothing can be made with the operator's resources until the operator runs. The
// operator makes the password, so it is never in the chart's values or in Helm's records.
func (h History) Ensure(ctx context.Context, config *rest.Config) (connection string, err error) {
	scheme := runtime.NewScheme()
	if err := errors.Join(cnpgv1.AddToScheme(scheme), corev1.AddToScheme(scheme)); err != nil {
		return "", err
	}
	c, err := client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		return "", err
	}
	cluster := h.cluster()
	if err := c.Patch(ctx, cluster, client.Apply, client.FieldOwner("isotope"), client.ForceOwnership); err != nil { //nolint:staticcheck // The typed form needs generated types that the operator does not publish.
		return "", fmt.Errorf("%w: %w", ErrNotYet, err)
	}
	var secret corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: h.Namespace, Name: HistoryName + "-app"}, &secret); apierrors.IsNotFound(err) {
		return "", ErrNotYet
	} else if err != nil {
		return "", err
	}
	if len(secret.Data["uri"]) == 0 {
		return "", ErrNotYet
	}
	return string(secret.Data["uri"]), nil
}

func (h History) cluster() *cnpgv1.Cluster {
	highlyAvailable := h.Instances > 1
	cluster := &cnpgv1.Cluster{
		TypeMeta:   metav1.TypeMeta{APIVersion: cnpgv1.SchemeGroupVersion.String(), Kind: cnpgv1.ClusterKind},
		ObjectMeta: metav1.ObjectMeta{Namespace: h.Namespace, Name: HistoryName, Labels: map[string]string{"app.kubernetes.io/managed-by": "isotope", "app.kubernetes.io/part-of": "isotope"}},
		Spec: cnpgv1.ClusterSpec{
			Instances: int(h.Instances), ImageName: image("postgresql", "18.7", "minimal"), PrimaryUpdateMethod: cnpgv1.PrimaryUpdateMethodSwitchover, EnablePDB: &highlyAvailable,
			StorageConfiguration: cnpgv1.StorageConfiguration{Size: h.Storage.String()},
			Bootstrap:            &cnpgv1.BootstrapConfiguration{InitDB: &cnpgv1.BootstrapInitDB{Database: "isotope", Owner: "isotope"}},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("512Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
			},
			PostgresConfiguration: cnpgv1.PostgresConfiguration{Parameters: map[string]string{"shared_buffers": "128MB"}},
		},
	}
	if h.StorageClass != "" {
		cluster.Spec.StorageConfiguration.StorageClass = &h.StorageClass
	}
	return cluster
}
