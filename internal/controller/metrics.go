package controller

import (
	"context"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/apply"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/project"
)

// Of Role and RoleBinding only those for the API server are written, and Kubernetes refuses a
// right in them that the controller does not have itself.
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=create;patch

// let allows the API server what it needs to read a database's log and statistics, in that
// database and no other.
func (r *databaseReconciler) let(ctx context.Context, db *v1alpha1.Database, e engine.Engine) error {
	labels := map[string]string{"isotope.splittingatom.io/database": db.Name}
	named := metav1.ObjectMeta{Name: "isotope-api-" + db.Name, Namespace: db.Namespace}
	if err := apply.Object(ctx, r.Client, db, &rbacv1.Role{ObjectMeta: named, Rules: e.Reads(db)}, labels); err != nil {
		return err
	}
	return apply.Object(ctx, r.Client, db, &rbacv1.RoleBinding{ObjectMeta: named, Subjects: []rbacv1.Subject{r.reader},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: named.Name}}, labels)
}

// gauges say of every database what only Isotope knows. Each replica exports them all.
type gauges struct{ reader client.Reader }

type gauge struct {
	is *prometheus.Desc
	of func(*v1alpha1.Database) (float64, bool)
}

func always(value func(*v1alpha1.Database) float64) func(*v1alpha1.Database) (float64, bool) {
	return func(db *v1alpha1.Database) (float64, bool) { return value(db), true }
}

func moment(at func(*v1alpha1.RecoveryStatus) *metav1.Time) func(*v1alpha1.Database) (float64, bool) {
	return func(db *v1alpha1.Database) (float64, bool) {
		if db.Status.Recovery == nil || at(db.Status.Recovery) == nil {
			return 0, false
		}
		return float64(at(db.Status.Recovery).Unix()), true
	}
}

func yes(so bool) float64 {
	if so {
		return 1
	}
	return 0
}

func exported() []gauge {
	name := func(name, help string) *prometheus.Desc {
		return prometheus.NewDesc("isotope_database_"+name, help, []string{"project", "database"}, nil)
	}
	return []gauge{
		{name("wanted", "1 for a database that has run and should serve, 0 for one that is stopped or being created."), always(func(db *v1alpha1.Database) float64 {
			return yes(db.Status.Version != "" && db.Status.Phase != v1alpha1.PhasePending && db.Spec.State != v1alpha1.StateStopped && db.DeletionTimestamp.IsZero())
		})},
		{name("ready", "1 while all of a database is as asked for."), always(func(db *v1alpha1.Database) float64 { return yes(db.Status.Phase == v1alpha1.PhaseReady) })},
		{name("operating", "1 while an operation runs on a database."), always(func(db *v1alpha1.Database) float64 {
			last := db.Status.LastOperation
			return yes(last != nil && !operation.Finished(last.Phase))
		})},
		{name("backups_failing", "1 while the last backup of a database failed, or its log does not reach the object store."), always(func(db *v1alpha1.Database) float64 {
			return yes(meta.IsStatusConditionFalse(db.Status.Conditions, v1alpha1.ConditionBackups))
		})},
		{name("storage_bytes", "Storage of each instance of a database."), always(func(db *v1alpha1.Database) float64 { return db.Spec.Storage.AsApproximateFloat64() })},
		{name("recoverable_from_timestamp_seconds", "The earliest time a database can be restored to."), moment(func(r *v1alpha1.RecoveryStatus) *metav1.Time { return r.EarliestPoint })},
		{name("recoverable_until_timestamp_seconds", "The latest time a database can be restored to."), moment(func(r *v1alpha1.RecoveryStatus) *metav1.Time { return r.LatestPoint })},
		{name("last_backup_timestamp_seconds", "When the last successful backup of a database ended."), moment(func(r *v1alpha1.RecoveryStatus) *metav1.Time { return r.LastBackupAt })},
	}
}

// Describe says nothing, because what there is depends on the databases.
func (gauges) Describe(chan<- *prometheus.Desc) {}

// Collect reads from the cache, and does not wait for it.
func (g gauges) Collect(out chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var databases v1alpha1.DatabaseList
	if err := g.reader.List(ctx, &databases); err != nil {
		return
	}
	for i := range databases.Items {
		db := &databases.Items[i]
		inProject, ok := strings.CutPrefix(db.Namespace, project.Namespace(""))
		if !ok {
			continue
		}
		for _, each := range exported() {
			if value, known := each.of(db); known {
				out <- prometheus.MustNewConstMetric(each.is, prometheus.GaugeValue, value, inProject, db.Name)
			}
		}
	}
}
