package objectstore

import (
	"context"
	"errors"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// The keys of the Secret that holds a store's keys.
const (
	SecretKeyID  = "ACCESS_KEY_ID"
	SecretAccess = "SECRET_ACCESS_KEY"
	// SecretRegion is only in the copy that a project has.
	SecretRegion = "REGION"
)

// TestError is a store that did not work with what was given. It says why, without the keys.
type TestError struct{ cause error }

func (e *TestError) Error() string { return "the object store was not saved: " + e.cause.Error() }

// SecretName is the Secret, in Isotope's own namespace, with the keys of a store.
func SecretName(store string) string { return "object-store-" + store }

// Register tests a store with the keys an administrator gives, and only if that works keeps
// both. namespace is Isotope's own. Nobody makes the Secret by hand (R-BKP-3).
func Register(ctx context.Context, c client.Client, open Opener, namespace, name string, spec v1alpha1.ObjectStoreSpec, keys Keys) (*v1alpha1.ObjectStore, error) {
	if keys.AccessKeyID == "" || keys.SecretAccessKey == "" {
		return nil, &TestError{errors.New("it needs an access key id and a secret access key")}
	}
	if err := Test(ctx, open(spec, keys), spec); err != nil {
		return nil, &TestError{err}
	}
	spec.CredentialsSecret = SecretName(name)
	store := &v1alpha1.ObjectStore{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: spec}
	if err := c.Create(ctx, store); err != nil {
		return nil, err
	}
	if err := SetKeys(ctx, c, namespace, store, keys); err != nil {
		return nil, errors.Join(err, c.Delete(context.WithoutCancel(ctx), store))
	}
	// The controller may have looked before there were keys.
	return store, useNewKeys(ctx, c, store)
}

// keysChanged says when the keys last changed, which has the controller use the new ones at once.
const keysChanged = "isotope.splittingatom.io/keys-changed"

// ReplaceKeys tests new keys, and only if they work uses them from now on.
func ReplaceKeys(ctx context.Context, c client.Client, open Opener, namespace string, store *v1alpha1.ObjectStore, keys Keys) error {
	if err := Test(ctx, open(store.Spec, keys), store.Spec); err != nil {
		return &TestError{err}
	}
	if err := SetKeys(ctx, c, namespace, store, keys); err != nil {
		return err
	}
	return useNewKeys(ctx, c, store)
}

func useNewKeys(ctx context.Context, c client.Client, store *v1alpha1.ObjectStore) error {
	before := store.DeepCopy()
	metav1.SetMetaDataAnnotation(&store.ObjectMeta, keysChanged, time.Now().UTC().Format(time.RFC3339Nano))
	return c.Patch(ctx, store, client.MergeFrom(before))
}

// SetKeys writes the Secret of a store, which goes when the store does.
func SetKeys(ctx context.Context, c client.Client, namespace string, store *v1alpha1.ObjectStore, keys Keys) error {
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: store.Spec.CredentialsSecret, Namespace: namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, c, secret, func() error {
		secret.Labels = map[string]string{"app.kubernetes.io/managed-by": "isotope"}
		secret.Data = map[string][]byte{SecretKeyID: []byte(keys.AccessKeyID), SecretAccess: []byte(keys.SecretAccessKey)}
		return controllerutil.SetControllerReference(store, secret, c.Scheme())
	})
	return err
}

// KeysOf reads the keys of a store from its Secret.
func KeysOf(ctx context.Context, reader client.Reader, namespace string, spec v1alpha1.ObjectStoreSpec) (Keys, error) {
	var secret corev1.Secret
	if err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: spec.CredentialsSecret}, &secret); err != nil {
		return Keys{}, err
	}
	return Keys{AccessKeyID: string(secret.Data[SecretKeyID]), SecretAccessKey: string(secret.Data[SecretAccess])}, nil
}
