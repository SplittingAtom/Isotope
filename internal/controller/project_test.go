package controller_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/kubetest"
	"github.com/splittingatom/isotope/internal/objectstore"
	"github.com/splittingatom/isotope/internal/objectstore/storetest"
	"github.com/splittingatom/isotope/internal/operation"
)

func amount(s string) *resource.Quantity { q := resource.MustParse(s); return &q }

func number(n int32) *int32 { return &n }

// memory is what every object store of these tests is, and goodKeys what it accepts.
var (
	memory   = &storetest.Memory{}
	goodKeys = objectstore.Keys{AccessKeyID: "good", SecretAccessKey: "good"}
)

// startController runs the controller until the test ends or stop is called.
func startController(t *testing.T, config *rest.Config, admission webhook.Server, change ...func(*controller.Options)) (stop func()) {
	t.Helper()
	options := controller.Options{Settle: time.Millisecond, Passes: time.Second, Namespace: "isotope-system", DefaultProject: "default", Webhook: admission, Engines: engine.NewSet(postgres.New()), OpenStore: memory.Open,
		Limits: v1alpha1.PlatformSettingsSpec{DefaultQuota: v1alpha1.Quota{CPU: amount("8"), Memory: amount("16Gi"), Storage: amount("200Gi"), Databases: number(10)}},
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, c := range change {
		c(&options)
	}
	manager, err := controller.New(config, options)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan error, 1)
	go func() { done <- manager.Start(ctx) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			t.Errorf("the controller stopped with: %v", err)
		}
	}
	t.Cleanup(stop)
	if admission != nil {
		eventually(t, "the admission check to be served", func() string {
			if err := admission.StartedChecker()(nil); err != nil {
				return err.Error()
			}
			return ""
		})
	}
	return stop
}

// eventually waits until check has nothing to say. What it returns must have words of its own: the
// output of a command alone may be empty, and then counts as success.
func eventually(t *testing.T, what string, check func() string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		problem := check()
		if problem == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited 20 seconds for %s: %s", what, problem)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// finish has the change of a database be over, whatever became of it. Nothing runs here.
func finish(t *testing.T, c client.Client, key client.ObjectKey) {
	t.Helper()
	eventually(t, "the operation of "+key.Name, func() string {
		var db v1alpha1.Database
		if err := c.Get(t.Context(), key, &db); err != nil {
			return err.Error()
		}
		last := db.Status.LastOperation
		if last == nil || last.Name != operation.Change(&db, db.Generation) {
			return "it has not begun"
		}
		if operation.Finished(last.Phase) {
			return ""
		}
		last.Phase = v1alpha1.OperationSucceeded
		if err := c.Status().Update(t.Context(), &db); err != nil {
			return err.Error()
		}
		return ""
	})
}

// quotaCounting does what Kubernetes' own quota controller does, which does not run here, for
// every namespace but iso-uncounted.
func quotaCounting(t *testing.T, c client.Client) {
	t.Helper()
	ctx := t.Context()
	go func() {
		for ctx.Err() == nil {
			var quotas corev1.ResourceQuotaList
			_ = c.List(ctx, &quotas)
			for _, quota := range quotas.Items {
				// Nothing is ever used up: what these tests delete has to be given back.
				status := corev1.ResourceQuotaStatus{Hard: quota.Spec.Hard, Used: corev1.ResourceList{}}
				for name := range quota.Spec.Hard {
					status.Used[name] = resource.Quantity{}
				}
				if quota.Namespace == "iso-uncounted" || equality.Semantic.DeepEqual(quota.Status, status) {
					continue
				}
				quota.Status = status
				_ = c.Status().Update(ctx, &quota) // A conflict is tried again in the next round.
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
}

// workingStore registers the object store "main" as an administrator does, and waits for its test.
func workingStore(t *testing.T, c client.Client) {
	t.Helper()
	if _, err := objectstore.Register(t.Context(), c, memory.Open, "isotope-system", "main", v1alpha1.ObjectStoreSpec{Bucket: "backups"}, goodKeys); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the object store", func() string {
		var store v1alpha1.ObjectStore
		if err := c.Get(t.Context(), client.ObjectKey{Name: "main"}, &store); err != nil || store.Status.Phase != v1alpha1.PhaseReady {
			return string(store.Status.Phase) + " is not ready"
		}
		return ""
	})
}

// waitForPresets waits for what a new installation starts with.
func waitForPresets(t *testing.T, c client.Client) {
	t.Helper()
	eventually(t, "the presets and catalog", func() string {
		for _, o := range []client.Object{&v1alpha1.ComputePreset{ObjectMeta: metav1.ObjectMeta{Name: "large"}}, &v1alpha1.PostgresCatalog{ObjectMeta: metav1.ObjectMeta{Name: "default"}}} {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
				return err.Error()
			}
		}
		return ""
	})
}

func TestProjects(t *testing.T) {
	cluster := kubetest.StartWithAdmission(t)
	c := cluster.Client
	config := cluster.AsController(t)
	serve := func() webhook.Server {
		return webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir})
	}
	stop := startController(t, config, serve())
	quotaCounting(t, c)

	get := func(t *testing.T, name string) *v1alpha1.Project {
		t.Helper()
		var p v1alpha1.Project
		if err := c.Get(t.Context(), client.ObjectKey{Name: name}, &p); err != nil {
			t.Fatal(err)
		}
		return &p
	}
	waitFor := func(t *testing.T, name string, phase v1alpha1.Phase, reason string) *v1alpha1.Project {
		t.Helper()
		var p *v1alpha1.Project
		eventually(t, name+" to be "+string(phase)+", "+reason, func() string {
			p = get(t, name)
			ready := meta.FindStatusCondition(p.Status.Conditions, v1alpha1.ConditionReady)
			if p.Status.Phase == phase && ready != nil && ready.Reason == reason && p.Status.ObservedGeneration == p.Generation {
				return ""
			}
			return "it is \"" + string(p.Status.Phase) + "\""
		})
		return p
	}
	create := func(t *testing.T, objects ...client.Object) {
		t.Helper()
		for _, o := range objects {
			if err := c.Create(t.Context(), o); err != nil {
				t.Fatal(err)
			}
		}
	}
	hard := func(t *testing.T, namespace, name string, resource corev1.ResourceName) string {
		t.Helper()
		var quota corev1.ResourceQuota
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &quota); err != nil {
			t.Fatal(err)
		}
		q := quota.Spec.Hard[resource]
		return q.String()
	}
	database := func(namespace, name string) *v1alpha1.Database {
		return &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: *amount("10Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	}

	t.Run("a new installation has a project bound to the seeded groups", func(t *testing.T) {
		eventually(t, "the first project", func() string {
			if err := c.Get(t.Context(), client.ObjectKey{Name: "default"}, &v1alpha1.Project{}); err != nil {
				return err.Error()
			}
			return ""
		})
		p := waitFor(t, "default", v1alpha1.PhaseReady, "NoObjectStore")
		groups := p.Spec.Groups
		if strings.Join(groups.Owners, ",") != "Isotope Owners" || strings.Join(groups.Members, ",") != "Isotope Members" || strings.Join(groups.Viewers, ",") != "Isotope Viewers" {
			t.Errorf("groups %+v", groups)
		}
		if p.Spec.MaintenanceWindow == nil || p.Status.Quota.CPU.String() != "8" || *p.Status.Quota.Databases != 10 {
			t.Errorf("no defaults: %+v", p)
		}
	})

	t.Run("a project gets a namespace with its quota, and keeps them", func(t *testing.T) {
		workingStore(t, c)
		waitForPresets(t, c)
		create(t, &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "apps"},
			Spec: v1alpha1.ProjectSpec{ObjectStore: "main", Quota: v1alpha1.Quota{CPU: amount("1500m"), Databases: number(2)}}})
		p := waitFor(t, "apps", v1alpha1.PhaseReady, "Ready")
		if p.Status.Namespace != "iso-apps" {
			t.Errorf("namespace %q", p.Status.Namespace)
		}
		const databases = "count/databases.isotope.splittingatom.io"
		for _, want := range []struct {
			quota    string
			resource corev1.ResourceName
			value    string
		}{
			{"isotope-compute", corev1.ResourceRequestsCPU, "1640m"}, {"isotope-compute", corev1.ResourceRequestsMemory, "17280Mi"},
			{"isotope-project", corev1.ResourceRequestsStorage, "200Gi"}, {"isotope-project", databases, "2"},
		} {
			if got := hard(t, "iso-apps", want.quota, want.resource); got != want.value {
				t.Errorf("%s: %s, want %s", want.resource, got, want.value)
			}
		}
		p.Spec.Quota.CPU = amount("4")
		if err := c.Update(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the changed quota", func() string {
			if got := hard(t, "iso-apps", "isotope-compute", corev1.ResourceRequestsCPU); got != "4140m" {
				return got
			}
			return ""
		})
		quota := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "isotope-project"}}
		if err := c.Delete(t.Context(), quota); err != nil {
			t.Fatal(err)
		}
		eventually(t, "a deleted quota to come back", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(quota), quota); err != nil {
				return err.Error()
			}
			return ""
		})
	})

	t.Run("a project is not ready before its quota is counted", func(t *testing.T) {
		create(t, &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "uncounted"}})
		waitFor(t, "uncounted", v1alpha1.PhasePending, "QuotaNotCounted")
		// Kubernetes looks at a new quota at once, and at one it did not understand much later.
		key, first := client.ObjectKey{Namespace: "iso-uncounted", Name: "isotope-project"}, &corev1.ResourceQuota{}
		if err := c.Get(t.Context(), key, first); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the quota to be replaced", func() string {
			var now corev1.ResourceQuota
			if err := c.Get(t.Context(), key, &now); err != nil {
				return err.Error()
			}
			if now.UID == first.UID {
				return "it is the same one"
			}
			return ""
		})
	})

	t.Run("somebody else's namespace is left alone", func(t *testing.T) {
		create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "iso-taken"}}, &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "taken"}})
		waitFor(t, "taken", v1alpha1.PhaseFailed, "NamespaceTaken")
		if err := c.Delete(t.Context(), get(t, "taken")); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the project to be gone", func() string {
			if err := c.Get(t.Context(), client.ObjectKey{Name: "taken"}, &v1alpha1.Project{}); !apierrors.IsNotFound(err) {
				return "it is still there"
			}
			return ""
		})
		var namespace corev1.Namespace
		if err := c.Get(t.Context(), client.ObjectKey{Name: "iso-taken"}, &namespace); err != nil || !namespace.DeletionTimestamp.IsZero() || len(namespace.Labels) > 1 {
			t.Errorf("the namespace was touched: %+v, %v", namespace.ObjectMeta, err)
		}
	})

	t.Run("a delete is refused while there is something to lose", func(t *testing.T) {
		create(t, database("iso-apps", "notes"), database("iso-apps", "shop"),
			&v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "before-upgrade"}, Spec: v1alpha1.BackupSpec{Database: "notes"}})
		refused := func(want string) {
			t.Helper()
			err := c.Delete(t.Context(), get(t, "apps"))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("got %v, want %q", err, want)
			}
			if !get(t, "apps").DeletionTimestamp.IsZero() {
				t.Fatal("the project is being deleted")
			}
		}
		refused(`project "apps" still has 2 databases (notes, shop) and 1 retained backup (before-upgrade)`)
		if err := c.DeleteAllOf(t.Context(), &v1alpha1.Database{}, client.InNamespace("iso-apps")); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the databases to be gone", func() string {
			var left v1alpha1.DatabaseList
			if err := c.List(t.Context(), &left, client.InNamespace("iso-apps")); err != nil || len(left.Items) > 0 {
				return fmt.Sprintf("%d are left, %v", len(left.Items), err)
			}
			return ""
		})
		refused(`still has 1 retained backup (before-upgrade); a project can be deleted when it has no databases and no retained backups`)
		if err := c.DeleteAllOf(t.Context(), &v1alpha1.Backup{}, client.InNamespace("iso-apps")); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a database created during the delete still keeps the project", func(t *testing.T) {
		// The same as a database created just after the check said yes: the delete is accepted, and
		// then there is one.
		if err := c.Patch(t.Context(), get(t, "default"), client.RawPatch(types.MergePatchType, []byte(`{"spec":{"groups":{"viewers":null}}}`))); err != nil {
			t.Fatal(err)
		}
		stop()
		p := get(t, "apps")
		if err := c.Delete(t.Context(), p); err == nil {
			t.Fatal("a delete was accepted while the admission check was not running")
		}
		if err := c.DeleteAllOf(t.Context(), &admissionv1.ValidatingWebhookConfiguration{}); err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		// Only a database's pod holds the project; somebody's own pod does not.
		if err := c.Create(t.Context(), &schedulingv1.PriorityClass{ObjectMeta: metav1.ObjectMeta{Name: controller.DatabasePriorityClass}}); err != nil {
			t.Fatal(err)
		}
		other := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "other"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "shell", Image: "example.com/shell"}}}}
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "late-1"}, Spec: corev1.PodSpec{PriorityClassName: controller.DatabasePriorityClass, Containers: []corev1.Container{{Name: "postgres", Image: "example.com/postgres",
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: *amount("100m"), corev1.ResourceMemory: *amount("64Mi")}}}}}}
		create(t, database("iso-apps", "late"), pod, other)
		startController(t, config, nil)
		waitFor(t, "apps", v1alpha1.PhaseDeleting, "NotEmpty")
		var namespace corev1.Namespace
		if err := c.Get(t.Context(), client.ObjectKey{Name: "iso-apps"}, &namespace); err != nil || !namespace.DeletionTimestamp.IsZero() {
			t.Fatalf("the namespace is going: %v", err)
		}
		if err := c.Delete(t.Context(), database("iso-apps", "late")); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "apps", v1alpha1.PhaseDeleting, "Stopping")
		if err := c.Delete(t.Context(), pod, client.GracePeriodSeconds(0)); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "apps", v1alpha1.PhaseDeleting, "Deleting")
		// Nothing removes a namespace here but the test: no controllers of Kubernetes run.
		if err := c.Get(t.Context(), client.ObjectKey{Name: "iso-apps"}, &namespace); err != nil || namespace.DeletionTimestamp.IsZero() {
			t.Fatalf("the namespace was not deleted: %v", err)
		}
		namespace.Spec.Finalizers = nil
		if err := c.SubResource("finalize").Update(t.Context(), &namespace); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the project to be gone", func() string {
			if err := c.Get(t.Context(), client.ObjectKey{Name: "apps"}, &v1alpha1.Project{}); !apierrors.IsNotFound(err) {
				return "it is still there"
			}
			return ""
		})
	})

	t.Run("a restart did not put back what an administrator changed", func(t *testing.T) {
		if got := get(t, "default").Spec.Groups; len(got.Viewers) != 0 || len(got.Owners) != 1 {
			t.Errorf("groups %+v", got)
		}
	})
}
