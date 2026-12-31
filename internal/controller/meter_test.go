package controller

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/objectstore"
	"github.com/splittingatom/isotope/internal/objectstore/storetest"
)

// recorded keeps what the meter says.
type recorded struct {
	History
	use     history.Usage
	backups map[string]int64
	kept    []string
}

func (r *recorded) SaveUsage(_ context.Context, _ time.Time, u history.Usage) error {
	r.use = u
	return nil
}

func (r *recorded) SaveBackupStorage(_ context.Context, b history.BackupStorage) error {
	r.backups[b.Project] = b.Bytes
	return nil
}

func (r *recorded) KeepBackupStorage(_ context.Context, projects []string) error {
	r.kept = projects
	return nil
}

func TestMeter(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	named := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name} }
	namespace := func(project string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "iso-" + project, Labels: map[string]string{LabelProject: project}}}
	}
	database := func(project, name, shape, state string) *v1alpha1.Database {
		return &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-" + project, Name: name},
			Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: resource.MustParse("10Gi"), Shape: shape, State: state}}
	}
	keys := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "isotope-system", Name: "keys"}, Data: map[string][]byte{objectstore.SecretKeyID: []byte("good"), objectstore.SecretAccess: []byte("good")}}
	wrong := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "isotope-system", Name: "wrong"}, Data: map[string][]byte{objectstore.SecretKeyID: []byte("bad"), objectstore.SecretAccess: []byte("bad")}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(keys, wrong,
		&v1alpha1.ObjectStore{ObjectMeta: named("main"), Spec: v1alpha1.ObjectStoreSpec{Bucket: "b", Prefix: "in", CredentialsSecret: "keys"}},
		&v1alpha1.ObjectStore{ObjectMeta: named("away"), Spec: v1alpha1.ObjectStoreSpec{Bucket: "b", CredentialsSecret: "wrong"}},
		&v1alpha1.ComputePreset{ObjectMeta: named("small"), Spec: v1alpha1.ComputePresetSpec{CPU: resource.MustParse("500m"), Memory: resource.MustParse("1Gi")}},
		&v1alpha1.Project{ObjectMeta: named("shop"), Spec: v1alpha1.ProjectSpec{ObjectStore: "main"}}, namespace("shop"),
		&v1alpha1.Project{ObjectMeta: named("shop-two"), Spec: v1alpha1.ProjectSpec{ObjectStore: "main"}}, namespace("shop-two"),
		&v1alpha1.Project{ObjectMeta: named("broken"), Spec: v1alpha1.ProjectSpec{ObjectStore: "away"}}, namespace("broken"),
		&v1alpha1.Project{ObjectMeta: named("none")}, namespace("none"),
		database("shop", "pair", v1alpha1.ShapeHighlyAvailable, v1alpha1.StateRunning),
		database("shop-two", "stopped", v1alpha1.ShapeSingle, v1alpha1.StateStopped),
	).Build()
	memory := &storetest.Memory{}
	contents := memory.Open(v1alpha1.ObjectStoreSpec{}, objectstore.Keys{AccessKeyID: "good", SecretAccessKey: "good"})
	for key, content := range map[string]string{"in/shop/pair-1/base/data": "12345", "in/shop/gone-2/wals/1": "123", "in/shop-two/stopped-3/base": "1", "shop/elsewhere": "1234567"} {
		if err := contents.Put(t.Context(), key, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	got := &recorded{backups: map[string]int64{}}
	m := &meter{client: c, history: got, log: slog.New(slog.NewTextHandler(io.Discard, nil)), stores: stores{reader: client.Reader(c), live: c, namespace: "isotope-system", open: memory.Open}}
	if err := m.count(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := (history.Usage{Databases: 2, CPUMillis: 1000, MemoryBytes: 2 << 30, StorageBytes: 30 << 30}); got.use != want {
		t.Errorf("got %+v, want %+v", got.use, want)
	}
	if err := m.weigh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(got.backups) != 2 || got.backups["shop"] != 8 || got.backups["shop-two"] != 1 {
		t.Errorf("got %v", got.backups)
	}
	// Within the hour only a project that is new, or has another store, is looked at.
	got.backups = map[string]int64{}
	var none v1alpha1.Project
	if err := c.Get(t.Context(), client.ObjectKey{Name: "none"}, &none); err != nil {
		t.Fatal(err)
	}
	none.Spec.ObjectStore = "main"
	if err := c.Update(t.Context(), &none); err != nil {
		t.Fatal(err)
	}
	if err := m.weigh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.backups["none"]; !ok || len(got.backups) != 1 {
		t.Errorf("got %v", got.backups)
	}
	// The project whose store does not answer keeps its last figure.
	if len(got.kept) != 4 {
		t.Errorf("kept %v", got.kept)
	}
}
