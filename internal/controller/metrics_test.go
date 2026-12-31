package controller_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/kubetest"
)

// A new database is scraped, and the API server may read of it what it has to, without anybody
// doing anything.
func TestMonitoring(t *testing.T) {
	cluster := kubetest.StartWithAdmission(t)
	c := cluster.Client
	if err := monitoringv1.AddToScheme(c.Scheme()); err != nil {
		t.Fatal(err)
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	_ = free.Close()
	startController(t, cluster.AsController(t), webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir}), func(o *controller.Options) {
		o.Engines = engine.NewSet(postgres.New(postgres.WithMonitoring()))
		o.MetricsAddress, o.NamespaceLabels = address, map[string]string{"example.com/monitoring": "true"}
	})
	waitForPresets(t, c)
	workingStore(t, c)
	if err := c.Create(t.Context(), &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "apps"}, Spec: v1alpha1.ProjectSpec{ObjectStore: "main"}}); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKey{Namespace: "iso-apps", Name: "notes"}
	eventually(t, "the namespace", func() string {
		var ns corev1.Namespace
		if err := c.Get(t.Context(), client.ObjectKey{Name: key.Namespace}, &ns); err != nil {
			return err.Error()
		}
		if ns.Labels["example.com/monitoring"] != "true" {
			return fmt.Sprintf("it has the labels %v", ns.Labels)
		}
		return ""
	})
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}, Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: *amount("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	eventually(t, "the database to be taken", func() string {
		if err := c.Create(t.Context(), db); err != nil {
			return err.Error()
		}
		return ""
	})
	var monitor monitoringv1.PodMonitor
	eventually(t, "the monitor", func() string {
		if err := c.Get(t.Context(), key, &monitor); err != nil {
			return err.Error()
		}
		return ""
	})
	if s := monitor.Spec; s.Selector.MatchLabels["cnpg.io/cluster"] != "notes" || len(s.PodMetricsEndpoints) != 1 || *s.PodMetricsEndpoints[0].RelabelConfigs[0].Replacement != "apps" || !metav1.IsControlledBy(&monitor, db) {
		t.Errorf("%+v", monitor)
	}

	var role rbacv1.Role
	var binding rbacv1.RoleBinding
	reader := client.ObjectKey{Namespace: key.Namespace, Name: "isotope-api-notes"}
	for _, object := range []client.Object{&role, &binding} {
		eventually(t, "the rights of the API server", func() string {
			if err := c.Get(t.Context(), reader, object); err != nil {
				return err.Error()
			}
			return ""
		})
	}
	if who := binding.Subjects; len(who) != 1 || who[0] != (rbacv1.Subject{Kind: "ServiceAccount", Name: "isotope-api", Namespace: "isotope-system"}) || len(role.Rules) != 3 {
		t.Errorf("%+v, %+v", who, role.Rules)
	}

	scrape := func() string {
		response, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + address + "/metrics")
		if err != nil {
			return err.Error()
		}
		defer func() { _ = response.Body.Close() }()
		text, _ := io.ReadAll(response.Body)
		return string(text)
	}
	metric := func(name, value string) string {
		return "isotope_database_" + name + `{database="notes",project="apps"} ` + value + "\n"
	}
	eventually(t, "the metrics of a database that is being created", func() string {
		text := scrape()
		for _, want := range []string{metric("wanted", "0"), metric("ready", "0"), metric("operating", "1"), metric("storage_bytes", "1.073741824e+09")} {
			if !strings.Contains(text, want) {
				return "no " + want + " in " + strings.Join(slices.Collect(func(yield func(string) bool) {
					for line := range strings.Lines(text) {
						if strings.Contains(line, "isotope_") && !yield(line) {
							return
						}
					}
				}), "")
			}
		}
		if strings.Contains(text, "recoverable") {
			return "it says when it can be restored to"
		}
		return ""
	})
}
