package postgres

import (
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestPodsAreHeld(t *testing.T) {
	now := time.Date(2027, 1, 6, 12, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		asked, had, phase string
		released          time.Duration // Before now.
		ready             int
		held, renew       bool
		want              bool
	}{
		"nothing new":                        {asked: "a", had: "a", phase: cnpgv1.PhaseHealthy, released: time.Hour, ready: 2, held: true, want: true},
		"something was asked for":            {asked: "b", had: "a", phase: cnpgv1.PhaseHealthy, released: time.Hour, ready: 2, held: true, want: false},
		"the operator has not begun":         {asked: "a", had: "a", phase: cnpgv1.PhaseHealthy, released: 10 * time.Second, ready: 2, want: false},
		"it is being done":                   {asked: "a", had: "a", phase: cnpgv1.PhaseUpgrade, released: time.Hour, ready: 1, want: false},
		"it is done":                         {asked: "a", had: "a", phase: cnpgv1.PhaseHealthy, released: 2 * time.Minute, ready: 2, want: true},
		"a held database with a lost server": {asked: "a", had: "a", phase: cnpgv1.PhaseUnrecoverable, released: time.Hour, ready: 1, held: true, want: true},
		"in the maintenance window":          {asked: "a", had: "a", phase: cnpgv1.PhaseHealthy, released: time.Hour, ready: 2, held: true, renew: true, want: false},
	} {
		t.Run(name, func(t *testing.T) {
			running := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{podsAnnotation: test.had, releasedAnnotation: now.Add(-test.released).Format(time.RFC3339)}},
				Spec: cnpgv1.ClusterSpec{Instances: 2}, Status: cnpgv1.ClusterStatus{Phase: test.phase, ReadyInstances: test.ready}}
			if test.held {
				running.Annotations[utils.ReconcilePodSpecAnnotationName] = "disabled"
			}
			cluster, pooler := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{podsAnnotation: test.asked}}}, &cnpgv1.Pooler{}
			hold(cluster, running, pooler, test.renew, now)
			if got := utils.IsPodSpecReconciliationDisabled(&cluster.ObjectMeta); got != test.want {
				t.Errorf("the cluster is held: %t, want %t", got, test.want)
			}
			if got := utils.IsPodSpecReconciliationDisabled(&pooler.ObjectMeta); got != test.want {
				t.Errorf("the pooler is held: %t, want %t", got, test.want)
			}
		})
	}
	t.Run("a new database", func(t *testing.T) {
		cluster := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{podsAnnotation: "a"}}}
		hold(cluster, nil, &cnpgv1.Pooler{}, false, now)
		if utils.IsPodSpecReconciliationDisabled(&cluster.ObjectMeta) || cluster.Annotations[releasedAnnotation] == "" {
			t.Errorf("got %v", cluster.Annotations)
		}
	})
}
