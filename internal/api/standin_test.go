package api_test

import (
	"strings"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// operate does what CloudNativePG would: databases run a moment after they are asked for. One
// whose name begins with "slow" never does.
func (w *world) operate(t *testing.T) {
	t.Helper()
	if err := cnpgv1.AddToScheme(w.kube.Scheme()); err != nil {
		t.Fatal(err)
	}
	go w.keepRunning(t)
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
			if stopped || running.Status.Phase != cnpgv1.PhaseHealthy || running.Status.ReadyInstances != running.Spec.Instances {
				running.Status.Phase, running.Status.ReadyInstances, running.Status.Instances = cnpgv1.PhaseHealthy, running.Spec.Instances, running.Spec.Instances
				_ = w.kube.Status().Update(ctx, running)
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
