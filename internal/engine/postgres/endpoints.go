package postgres

import (
	"strconv"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// poolerName is the name of the pooler and of its service, which is the pooled endpoint.
func poolerName(db *v1alpha1.Database) string { return db.Name + "-pooled" }

// poolers is how many instances the pooler has (R-CONN-1).
func poolers(db *v1alpha1.Database) int32 {
	if db.Spec.Shape == highlyAvailable {
		return 2
	}
	return 1
}

// hostNames are the ways to write a service's address inside the cluster.
func hostNames(service, namespace string) []string {
	return []string{service, service + "." + namespace, service + "." + namespace + ".svc", service + "." + namespace + ".svc.cluster.local"}
}

// endpoints follow from the name alone, so nothing that happens to a database changes them.
func endpoints(db *v1alpha1.Database) *v1alpha1.Endpoints {
	host := func(service string) string { return service + "." + db.Namespace + ".svc" }
	e := &v1alpha1.Endpoints{Pooled: host(poolerName(db)), Direct: host(db.Name + "-rw")}
	if db.Spec.Shape == highlyAvailable || db.Spec.ReadReplicas > 0 {
		e.ReadOnly = host(db.Name + "-ro")
	}
	return e
}

// pooler is the PgBouncer in front of the primary.
func pooler(db *v1alpha1.Database, preset v1alpha1.ComputePresetSpec) *cnpgv1.Pooler {
	n := poolers(db)
	// All poolers together leave a fifth of the connections to direct clients and the operator.
	server := max(preset.Postgres.MaxConnections*4/5/n, 1)
	// With the database stopped there is nothing to connect to, and its quota is given back.
	running := n
	if db.Spec.State == v1alpha1.StateStopped {
		running = 0
	}
	return &cnpgv1.Pooler{
		ObjectMeta: metav1.ObjectMeta{Name: poolerName(db), Namespace: db.Namespace},
		Spec: cnpgv1.PoolerSpec{
			Cluster: cnpgv1.LocalObjectReference{Name: db.Name}, Type: cnpgv1.PoolerTypeRW, Instances: &running,
			PgBouncer: &cnpgv1.PgBouncerSpec{PoolMode: cnpgv1.PgBouncerPoolModeTransaction, Parameters: map[string]string{
				"client_tls_sslmode": "require",
				"max_client_conn":    strconv.Itoa(int(preset.Postgres.MaxConnections) * 10),
				"max_db_connections": strconv.Itoa(int(server)),
				// For one user. Several can fill the pool together, and one alone cannot.
				"default_pool_size": strconv.Itoa(int(max(server/2, 1))),
				// After a switchover PgBouncer first waits for the pod that is gone, and then before it
				// tries again. Both are 15 seconds by default, and every client waits for them (ISO-4).
				"server_connect_timeout": "2",
				"server_login_retry":     "1",
			}},
			Template: &cnpgv1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "pgbouncer", Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
				}}},
				Affinity: &corev1.Affinity{PodAntiAffinity: &corev1.PodAntiAffinity{PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
					Weight: 100, PodAffinityTerm: corev1.PodAffinityTerm{TopologyKey: corev1.LabelHostname,
						LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"cnpg.io/poolerName": poolerName(db)}}},
				}}}},
			}},
		},
	}
}
