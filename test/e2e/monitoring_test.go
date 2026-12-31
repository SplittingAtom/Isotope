//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/prometheus"
)

const (
	monitoringLabel = "splittingatom.io/monitoring"
	// metricsPort is where the controller, which runs beside the cluster here, serves its metrics.
	metricsPort = "18081"
)

// monitoring is ISO-32 with the real Prometheus Operator: nobody tells it about a database.
func monitoring(t *testing.T, c client.Client) {
	cluster, err := prometheus.New(os.Getenv("E2E_PROMETHEUS"))
	if err != nil {
		t.Fatal(err)
	}
	if err := monitoringv1.AddToScheme(c.Scheme()); err != nil {
		t.Fatal(err)
	}
	// What the chart installs beside Isotope.
	alerts, err := os.ReadFile(filepath.Join("..", "..", "charts", "isotope", "monitoring", "alerts.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	rules := &monitoringv1.PrometheusRule{ObjectMeta: metav1.ObjectMeta{Name: "isotope", Namespace: "isotope-system"}}
	if err := yaml.UnmarshalStrict(alerts, &rules.Spec.Groups); err != nil {
		t.Fatal(err)
	}
	_ = c.Delete(t.Context(), rules.DeepCopy())
	if err := c.Create(t.Context(), rules); err != nil {
		t.Fatal(err)
	}
	t.Run("a new database is scraped", func(t *testing.T) { t.Parallel(); scraped(t, c, cluster) })
	t.Run("a backup that fails raises its alert", func(t *testing.T) { t.Parallel(); alarmed(t, c, cluster) })
}

func scraped(t *testing.T, c client.Client, cluster *prometheus.Client) {
	const name = "watched"
	removeAfter(t, c, name)
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.DatabaseSpec{
		Shape: "highly-available", Preset: "tiny", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	if err := c.Create(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	db = waitReady(t, c, name)
	if _, err := sql(t, name, "create table lamps (id int); insert into lamps select generate_series(1, 1000)"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := sql(t, name, "select count(*) from lamps where id > 7"); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = sql(t, name, "select * from curtains")

	// As the API server, with the rights of its service account and no others.
	config, err := ctrl.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	config.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:isotope-system:isotope-api"}
	pods, err := kubernetes.NewForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	api, err := client.New(config, client.Options{Scheme: c.Scheme()})
	if err != nil {
		t.Fatal(err)
	}
	e := postgres.New(postgres.WithDialer(forward), postgres.WithLogs(postgres.PodLogs(pods)))

	t.Run("the seven series", func(t *testing.T) {
		preset := v1alpha1.ComputePresetSpec{CPU: resource.MustParse("100m"), Memory: resource.MustParse("384Mi")}
		instances := map[engine.MetricName]int{engine.ReplicationLag: 1, engine.RecoverableWindow: 1}
		for _, s := range e.Series(db, preset) {
			within(t, 4*time.Minute, string(s.Name), func() string {
				to, want := time.Now(), 2
				if n, ok := instances[s.Name]; ok {
					want = n
				}
				lines, err := cluster.Range(t.Context(), s.Query(2*time.Minute), to.Add(-time.Minute), to, 15*time.Second)
				if err != nil {
					return err.Error()
				}
				if len(lines) != want {
					return "it has not as many lines as it should: " + s.Query(2*time.Minute)
				}
				if s.LimitQuery != "" {
					if limit, err := cluster.Now(t.Context(), s.LimitQuery); err != nil || len(limit) != 1 || limit[0].Points[0].Value != 50 {
						return "its limit is not known"
					}
				}
				last := lines[0].Points[len(lines[0].Points)-1].Value
				t.Logf("%s: %g %s", s.Name, last, s.Unit)
				return ""
			})
		}
	})

	t.Run("every panel of the dashboards has something to show", func(t *testing.T) {
		files, err := filepath.Glob(filepath.Join("..", "..", "charts", "isotope", "monitoring", "*.json"))
		if err != nil || len(files) != 2 {
			t.Fatal(files, err)
		}
		for _, file := range files {
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var dashboard struct {
				Panels []struct {
					Title   string
					Targets []struct{ Expr string }
				}
			}
			if err := json.Unmarshal(text, &dashboard); err != nil {
				t.Fatal(err)
			}
			for _, panel := range dashboard.Panels {
				for _, target := range panel.Targets {
					query := strings.NewReplacer("$__rate_interval", "1m", "$project", project, "$database", name).Replace(target.Expr)
					within(t, 2*time.Minute, panel.Title, func() string {
						lines, err := cluster.Now(t.Context(), query)
						if err != nil {
							return err.Error()
						}
						if len(lines) == 0 && !strings.HasPrefix(query, "count(ALERTS") {
							return "there is nothing: " + query
						}
						return ""
					})
				}
			}
		}
	})

	t.Run("top queries", func(t *testing.T) {
		top, err := e.TopQueries(t.Context(), api, db, engine.ByCalls, 50)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, q := range top.Queries {
			found = found || q.Text == "select count(*) from lamps where id > $1" && q.Calls == 3 && q.Rows == 3 && q.Total > 0
			if q.Role == "postgres" || strings.HasPrefix(q.Role, "isotope") || strings.HasPrefix(q.Role, "cnpg") {
				t.Errorf("%+v is not the database's own", q)
			}
		}
		if !found || top.Since == nil {
			t.Errorf("%+v", top)
		}
	})

	t.Run("logs", func(t *testing.T) {
		lines, err := e.Logs(t.Context(), api, db, engine.LogQuery{Limit: 1000, Severity: engine.Errors})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, l := range lines {
			found = found || l.Message == `relation "curtains" does not exist` && l.Code == "42P01" && l.Instance == primary(t, name) && l.Statement == "select * from curtains" && !l.Time.IsZero()
		}
		if !found {
			t.Errorf("%+v", lines)
		}
		if all, err := e.Logs(t.Context(), api, db, engine.LogQuery{Limit: 1000, Severity: engine.AllSeverities}); err != nil || len(all) <= len(lines) {
			t.Errorf("%d lines, %v", len(all), err)
		}
	})

	t.Run("the API server may read nothing else", func(t *testing.T) {
		for _, secret := range []string{name + "-superuser", name + "-app", name + "-server"} {
			if err := api.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: secret}, &corev1.Secret{}); err == nil {
				t.Errorf("it reads the Secret %s", secret)
			}
		}
		if err := api.List(t.Context(), &corev1.SecretList{}, client.InNamespace(namespace)); err == nil {
			t.Error("it lists Secrets")
		}
	})
}

// unluckyNamespace is that of a project whose keys for the object store go bad.
const unluckyNamespace = "iso-e2e-unlucky"

func alarmed(t *testing.T, c client.Client, cluster *prometheus.Client) {
	const unlucky = "unlucky"
	p := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: strings.TrimPrefix(unluckyNamespace, "iso-")}, Spec: v1alpha1.ProjectSpec{ObjectStore: "main"}}
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: unluckyNamespace, Name: unlucky}, Spec: v1alpha1.DatabaseSpec{
		Preset: "tiny", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	within(t, 2*time.Minute, "the project", func() string {
		if p.UID == "" {
			if err := c.Create(t.Context(), p); err != nil {
				return err.Error()
			}
		}
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
			return err.Error()
		}
		return isReady(&p.Status.Status, p.Generation)
	})
	if err := c.Create(t.Context(), db); client.IgnoreAlreadyExists(err) != nil {
		t.Fatal(err)
	}
	within(t, 5*time.Minute, "a database with a backup", func() string {
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), db); err != nil {
			return err.Error()
		}
		if db.Status.Recovery == nil || db.Status.Recovery.LastBackupAt == nil {
			return "it has none"
		}
		return isReady(&db.Status.Status, db.Generation)
	})
	firing := func() (int, error) {
		lines, err := cluster.Now(t.Context(), `ALERTS{alertname="IsotopeBackupFailed",project="e2e-unlucky",database="unlucky",alertstate="firing",severity="critical"}`)
		return len(lines), err
	}
	if n, err := firing(); n != 0 || err != nil {
		t.Fatalf("the alert is there before anything failed: %d, %v", n, err)
	}

	// Isotope puts the right keys back whenever something changes, so they go bad again and again.
	attempts, last := 0, &v1alpha1.Backup{}
	within(t, 6*time.Minute, "the alert", func() string {
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: unluckyNamespace, Name: "isotope-object-store"}}
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(secret), secret); err != nil {
			return err.Error()
		}
		for key := range secret.Data {
			secret.Data[key] = []byte("wrong")
		}
		if err := c.Update(t.Context(), secret); err != nil {
			return err.Error()
		}
		if last.Name != "" {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(last), last); err != nil {
				return err.Error()
			}
		}
		if last.Name == "" || last.Status.Phase == v1alpha1.PhaseReady {
			attempts++
			last = &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: unluckyNamespace, Name: "doomed-" + string(rune('a'+attempts))}, Spec: v1alpha1.BackupSpec{Database: unlucky}}
			if err := c.Create(t.Context(), last); err != nil {
				return err.Error()
			}
		}
		n, err := firing()
		if err != nil {
			return err.Error()
		}
		if n == 0 {
			return "the backup " + last.Name + " is " + string(last.Status.Phase)
		}
		return ""
	})
	t.Logf("the alert fires after %d backups; the last is %s", attempts, last.Status.Phase)
}
