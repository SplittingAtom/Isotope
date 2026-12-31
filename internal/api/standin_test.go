package api_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/objectstore"
)

// operate does what CloudNativePG would: databases run a moment after they are asked for. One
// whose name begins with "slow" never does.
func (w *world) operate(t *testing.T) {
	t.Helper()
	go w.keepRunning(t)
}

// backedUp is the namespace of the project whose databases really are backed up, as far as Isotope
// can tell. Those of the others wait for their first backup.
const backedUp = "iso-mend"

func majorOf(running *cnpgv1.Cluster) int {
	image, _, _ := strings.Cut(running.Spec.ImageName, "@")
	major, _, _ := strings.Cut(image[strings.LastIndex(image, ":")+1:], ".")
	n, _ := strconv.Atoi(major)
	return n
}

// backUp puts something in the store for every backup that was asked for.
func (w *world) backUp(t *testing.T, running *cnpgv1.Cluster) {
	ctx := t.Context()
	var backups cnpgv1.BackupList
	_ = w.kube.List(ctx, &backups, client.InNamespace(running.Namespace))
	store := w.stores.Open(v1alpha1.ObjectStoreSpec{Bucket: "backups"}, objectstore.Keys{AccessKeyID: "good", SecretAccessKey: "good"})
	for i := range backups.Items {
		b := &backups.Items[i]
		if b.Spec.Cluster.Name != running.Name || b.Status.Phase == cnpgv1.BackupPhaseCompleted {
			continue
		}
		folder, now := strings.TrimPrefix(running.Namespace, "iso-")+"/"+running.Spec.Plugins[0].Parameters["serverName"], metav1.Now()
		id := now.UTC().Format("20060102T150405")
		for _, file := range []string{"/base/" + id + "/data.tar.gz", "/wals/0000000100000000/000000010000000000000001.gz"} {
			_ = store.Put(ctx, folder+file, []byte("12345"))
		}
		b.Status.Phase, b.Status.StartedAt, b.Status.StoppedAt, b.Status.BackupID = cnpgv1.BackupPhaseCompleted, &now, &now, id
		_ = w.kube.Status().Update(ctx, b)
	}
}

func (w *world) keepRunning(t *testing.T) {
	ctx := t.Context()
	for ctx.Err() == nil {
		time.Sleep(200 * time.Millisecond)
		var clusters cnpgv1.ClusterList
		if err := w.kube.List(ctx, &clusters); err != nil && ctx.Err() == nil {
			t.Error(err)
			return
		}
		for i := range clusters.Items {
			running := &clusters.Items[i]
			if strings.HasPrefix(running.Name, "slow") {
				continue
			}
			key := client.ObjectKeyFromObject(running)
			const hibernation = "cnpg.io/hibernation"
			stopped := meta.IsStatusConditionTrue(running.Status.Conditions, hibernation)
			if running.Annotations[hibernation] == "on" {
				if !stopped {
					meta.SetStatusCondition(&running.Status.Conditions, metav1.Condition{Type: hibernation, Status: metav1.ConditionTrue, Reason: "Hibernated"})
					running.Status.ReadyInstances = 0
					_ = w.kube.Status().Update(ctx, running)
				}
				continue
			}
			if stopped {
				meta.RemoveStatusCondition(&running.Status.Conditions, hibernation)
			}
			if key.Namespace == backedUp {
				running.Status.CurrentPrimary = running.Name + "-1"
				w.backUp(t, running)
			}
			major := majorOf(running)
			if data := running.Status.PGDataImageInfo; stopped || running.Status.Phase != cnpgv1.PhaseHealthy || running.Status.ReadyInstances != running.Spec.Instances || data == nil || data.MajorVersion != major {
				running.Status.PGDataImageInfo = &cnpgv1.ImageInfo{Image: running.Spec.ImageName, MajorVersion: major}
				running.Status.Phase, running.Status.ReadyInstances, running.Status.Instances = cnpgv1.PhaseHealthy, running.Spec.Instances, running.Spec.Instances
				_ = w.kube.Status().Update(ctx, running)
			}
			for n := range running.Spec.Instances {
				_ = w.kube.Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name + "-" + strconv.Itoa(n+1), Labels: map[string]string{"cnpg.io/cluster": key.Name, "cnpg.io/podRole": "instance"}},
					Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "postgres", Image: "example.com/postgres"}}}})
			}
			var logical cnpgv1.Database
			if w.kube.Get(ctx, key, &logical) == nil && (logical.Status.Applied == nil || logical.Status.ObservedGeneration != logical.Generation) {
				applied := true
				logical.Status.Applied, logical.Status.ObservedGeneration = &applied, logical.Generation
				_ = w.kube.Status().Update(ctx, &logical)
			}
			labels := map[string]string{"cnpg.io/poolerName": key.Name + "-pooled"}
			pooler := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name + "-pooled"}, Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels},
				Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pgbouncer", Image: "example.com/pgbouncer"}}}}}}
			_ = w.kube.Create(ctx, pooler)
			if w.kube.Get(ctx, client.ObjectKeyFromObject(pooler), pooler) == nil && pooler.Status.ReadyReplicas != 2 {
				pooler.Status.Replicas, pooler.Status.ReadyReplicas = 2, 2
				_ = w.kube.Status().Update(ctx, pooler)
			}
		}
	}
}
