package controller_test

import (
	"fmt"
	"strings"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/kubetest"
	"github.com/splittingatom/isotope/internal/pgtest"
)

// A real Postgres says how much it uses, which even when it is empty is most of the 40Mi that
// these databases have. The volumes are only on paper.
func TestStorageGrowth(t *testing.T) {
	cluster := kubetest.StartWithAdmission(t)
	c, server := cluster.Client, pgtest.StartOperator(t)
	for _, add := range []error{cnpgv1.AddToScheme(c.Scheme()), storagev1.AddToScheme(c.Scheme())} {
		if add != nil {
			t.Fatal(add)
		}
	}
	startController(t, cluster.AsController(t), webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir}),
		func(o *controller.Options) {
			o.Engines = engine.NewSet(postgres.New(postgres.WithConnection(server.Open)))
		})
	quotaCounting(t, c)
	waitForPresets(t, c)
	workingStore(t, c)
	create := func(t *testing.T, o client.Object) {
		t.Helper()
		if err := c.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	yes := true
	create(t, &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "grows"}, Provisioner: "example.com/disk", AllowVolumeExpansion: &yes})
	create(t, &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "fixed"}, Provisioner: "example.com/disk"})
	p := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "apps"}, Spec: v1alpha1.ProjectSpec{ObjectStore: "main",
		Quota: v1alpha1.Quota{CPU: amount("8"), Memory: amount("16Gi"), Storage: amount("1700Mi"), Databases: number(10)}}}
	create(t, p)
	eventually(t, "the project", func() string {
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil || p.Status.Phase != v1alpha1.PhaseReady {
			return fmt.Sprintf("it is %q", p.Status.Phase)
		}
		return ""
	})
	// database makes one that runs, with a volume of a class.
	database := func(t *testing.T, name, limit, class string) client.ObjectKey {
		t.Helper()
		key := client.ObjectKey{Namespace: "iso-apps", Name: name}
		db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: name},
			Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: *amount("40Mi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
		if limit != "" {
			db.Spec.StorageGrowthLimit = amount(limit)
		}
		create(t, db)
		claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: name + "-1", Labels: map[string]string{"cnpg.io/cluster": name}},
			Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &class, AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: *amount("40Mi")}}}}
		create(t, claim)
		claim.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: *amount("40Mi")}
		if err := c.Status().Update(t.Context(), claim); err != nil {
			t.Fatal(err)
		}
		pretendRunning(t, c, name)
		return key
	}
	get := func(t *testing.T, key client.ObjectKey) *v1alpha1.Database {
		t.Helper()
		var db v1alpha1.Database
		if err := c.Get(t.Context(), key, &db); err != nil {
			t.Fatal(err)
		}
		return &db
	}
	says := func(t *testing.T, key client.ObjectKey, reason, message string) {
		t.Helper()
		eventually(t, key.Name+" to say "+reason, func() string {
			db := get(t, key)
			storage := meta.FindStatusCondition(db.Status.Conditions, v1alpha1.ConditionStorage)
			if storage == nil || storage.Reason != reason || !strings.Contains(storage.Message, message) {
				return fmt.Sprintf("it is %s, %d%% full, and says %+v", db.Status.Phase, db.Status.StorageUsedPercent, storage)
			}
			return ""
		})
	}
	grown := func(t *testing.T, key client.ObjectKey, size string) {
		t.Helper()
		claim := &corev1.PersistentVolumeClaim{}
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: key.Namespace, Name: key.Name + "-1"}, claim); err != nil {
			t.Fatal(err)
		}
		claim.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: *amount(size)}
		if err := c.Status().Update(t.Context(), claim); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("off", func(t *testing.T) {
		key := database(t, "off", "", "grows")
		says(t, key, "GrowthOff", "The storage of 40Mi is nearly full, and automatic growth is off")
		if db := get(t, key); db.Spec.Storage.String() != "40Mi" || db.Status.StorageUsedPercent < 80 || db.Status.Phase != v1alpha1.PhaseReady {
			t.Errorf("%s, %d%%, %s", db.Spec.Storage.String(), db.Status.StorageUsedPercent, db.Status.Phase)
		}
	})

	t.Run("one step to its limit, and done when the volume is", func(t *testing.T) {
		key := database(t, "grows", "1500Mi", "grows")
		eventually(t, "it to wait for the volume", func() string {
			db := get(t, key)
			if last := db.Status.LastOperation; db.Spec.Storage.String() != "1500Mi" || last == nil || last.Type != v1alpha1.OperationResize || !strings.Contains(last.Message, "growing to 1500Mi; 0 of 1 volumes have it") {
				return fmt.Sprintf("%s, %+v", db.Spec.Storage.String(), last)
			}
			return ""
		})
		var op v1alpha1.Operation
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: key.Namespace, Name: get(t, key).Status.LastOperation.Name}, &op); err != nil || op.Spec.Requester.Kind != "system" || op.Spec.Requester.Name != "Automatic storage growth" {
			t.Errorf("asked for by %+v, %v", op.Spec.Requester, err)
		}
		grown(t, key, "1500Mi")
		says(t, key, "Enough", "")
		if db := get(t, key); db.Generation != 2 || db.Status.StorageUsedPercent > 10 {
			t.Errorf("generation %d, %d%% full", db.Generation, db.Status.StorageUsedPercent)
		}
	})

	t.Run("not over the quota", func(t *testing.T) {
		key := database(t, "poor", "3Gi", "grows")
		says(t, key, "CannotGrow", `storage: 2008Mi requested, 120Mi available of 1700Mi`)
	})

	t.Run("not where volumes cannot grow", func(t *testing.T) {
		key := database(t, "fixed", "", "fixed")
		says(t, key, "GrowthOff", "")
		db := get(t, key)
		for what, change := range map[string]func(*v1alpha1.DatabaseSpec){
			"more storage":     func(s *v1alpha1.DatabaseSpec) { s.Storage = *amount("41Mi") },
			"automatic growth": func(s *v1alpha1.DatabaseSpec) { s.StorageGrowthLimit = amount("41Mi") },
		} {
			changed := db.DeepCopy()
			change(&changed.Spec)
			if err := c.Patch(t.Context(), changed, client.MergeFrom(db)); err == nil || !strings.Contains(err.Error(), `stays at 40Mi: its storage class "fixed" does not let a volume grow`) {
				t.Errorf("%s: %v", what, err)
			}
		}
	})

	t.Run("a full one that does not run grows one step at a time", func(t *testing.T) {
		if err := c.Patch(t.Context(), &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "apps"}}, client.RawPatch("application/merge-patch+json", []byte(`{"spec":{"quota":{"storage":"100Gi"}}}`))); err != nil {
			t.Fatal(err)
		}
		key := client.ObjectKey{Namespace: "iso-apps", Name: "poor"}
		var running cnpgv1.Cluster
		if err := c.Get(t.Context(), key, &running); err != nil {
			t.Fatal(err)
		}
		running.Status.Phase = "Not enough disk space"
		if err := c.Status().Update(t.Context(), &running); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the first step", func() string {
			if db := get(t, key); db.Spec.Storage.String() != "2Gi" {
				return db.Spec.Storage.String()
			}
			return ""
		})
		grown(t, key, "2Gi")
		// The operator has not started the server again yet, so it still says that it is full.
		eventually(t, "the volume to be seen", func() string {
			if db := get(t, key); db.Status.LastOperation == nil || db.Status.LastOperation.Message != "The storage is full, and the database does not run. Give it more storage." {
				return fmt.Sprintf("%+v", db.Status.LastOperation)
			}
			return ""
		})
		if db := get(t, key); db.Spec.Storage.String() != "2Gi" {
			t.Errorf("it went on to %s", db.Spec.Storage.String())
		}
	})
}

// A replica that finds no node goes when fewer are wanted, and nothing else does.
func TestReplicaWithoutNode(t *testing.T) {
	cluster := kubetest.StartWithAdmission(t)
	c := cluster.Client
	if err := cnpgv1.AddToScheme(c.Scheme()); err != nil {
		t.Fatal(err)
	}
	startController(t, cluster.AsController(t), webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir}))
	quotaCounting(t, c)
	waitForPresets(t, c)
	workingStore(t, c)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "apps"}, Spec: v1alpha1.ProjectSpec{ObjectStore: "main"}}
	must(c.Create(t.Context(), p))
	eventually(t, "the project", func() string {
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil || p.Status.Phase != v1alpha1.PhaseReady {
			return fmt.Sprintf("it is %q", p.Status.Phase)
		}
		return ""
	})
	key := client.ObjectKey{Namespace: "iso-apps", Name: "wide"}
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
		Spec: v1alpha1.DatabaseSpec{Preset: "small", ReadReplicas: 2, Storage: *amount("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	must(c.Create(t.Context(), db))
	for i, state := range []corev1.PodCondition{
		{Type: corev1.PodReady, Status: corev1.ConditionTrue},
		{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable, Message: "0/2 nodes are available"},
		{Type: corev1.PodReady, Status: corev1.ConditionTrue},
	} {
		meta := metav1.ObjectMeta{Namespace: key.Namespace, Name: fmt.Sprintf("wide-%d", i+1), Labels: map[string]string{"cnpg.io/cluster": "wide", "cnpg.io/podRole": "instance"}}
		pod := &corev1.Pod{ObjectMeta: meta, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "postgres", Image: "example.com/postgres",
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": *amount("1m"), "memory": *amount("1Mi")}, Limits: corev1.ResourceList{"cpu": *amount("1m"), "memory": *amount("1Mi")}}}}}}
		must(c.Create(t.Context(), pod))
		pod.Status.Conditions = []corev1.PodCondition{state}
		must(c.Status().Update(t.Context(), pod))
		must(c.Create(t.Context(), &corev1.PersistentVolumeClaim{ObjectMeta: meta, Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: *amount("1Gi")}}}}))
	}
	var running cnpgv1.Cluster
	eventually(t, "the cluster", func() string {
		if err := c.Get(t.Context(), key, &running); err != nil {
			return err.Error()
		}
		return ""
	})
	running.Status.Phase, running.Status.ReadyInstances, running.Status.CurrentPrimary, running.Status.TargetPrimary = cnpgv1.PhaseWaitingForInstancesToBeActive, 2, "wide-1", "wide-1"
	must(c.Status().Update(t.Context(), &running))
	eventually(t, "it to say why", func() string {
		must(c.Get(t.Context(), key, db))
		ready := meta.FindStatusCondition(db.Status.Conditions, v1alpha1.ConditionReady)
		if ready == nil || db.Status.Phase != v1alpha1.PhaseFailed || !strings.Contains(ready.Message, "needs a node of its own with room for its preset. Kubernetes says: 0/2 nodes are available") {
			return fmt.Sprintf("%+v", ready)
		}
		return ""
	})
	var pods corev1.PodList
	must(c.List(t.Context(), &pods, client.InNamespace(key.Namespace), client.MatchingLabels{"cnpg.io/cluster": "wide"}))
	if len(pods.Items) != 3 {
		t.Fatalf("%d pods are left while three are wanted", len(pods.Items))
	}
	before := db.DeepCopy()
	db.Spec.ReadReplicas = 1
	must(c.Patch(t.Context(), db, client.MergeFrom(before))) // Nothing keeps this out.
	eventually(t, "the one without a node to go", func() string {
		must(c.List(t.Context(), &pods, client.InNamespace(key.Namespace), client.MatchingLabels{"cnpg.io/cluster": "wide"}))
		if len(pods.Items) != 2 || pods.Items[0].Name != "wide-1" || pods.Items[1].Name != "wide-3" {
			return fmt.Sprintf("%d are left", len(pods.Items))
		}
		return ""
	})
}
