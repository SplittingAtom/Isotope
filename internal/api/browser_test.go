//go:build browser

package api_test

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/internal/history"
)

const dist = "../../console/dist"

// TestConsole uses the built console in a real browser, with the API server and the controller
// behind it. The tests themselves are in console/browser. HOLD=1 keeps the site up, to look at.
func TestConsole(t *testing.T) {
	w := consoleWorld(t)

	w.must(t, "key-admin", "POST", "/object-stores", goodStore, 201)
	eventually(t, "the store", func() string {
		if a := w.must(t, "key-admin", "GET", "/object-stores", "", 200); !strings.Contains(a.text, `"phase":"Ready"`) {
			return a.text
		}
		return ""
	})
	const shopping = `{"owners":["Shop Leads"],"members":["Shop"],"viewers":["Support"]}`
	for name, groups := range map[string]string{
		"new":     shopping,
		"tight":   shopping + `,"quota":{"cpu":"1","memory":"2Gi","storage":"20Gi","databases":3}`,
		"tune":    shopping,
		"shop":    `{"owners":["Shop Leads"],"members":["Shop"],"viewers":["Support"]}`,
		"finance": `{"owners":["Finance"]}`,
		"people":  `{"owners":["Shop Leads"]}`,
		"spare":   `{}`,
		"empty":   `{"members":["Shop"],"viewers":["Support"]}`,
	} {
		w.must(t, "key-admin", "POST", "/projects", `{"name":"`+name+`","objectStore":"main","groups":`+groups+`}`, 201)
		eventually(t, "the project "+name, func() string {
			if a := w.must(t, "key-admin", "GET", "/projects/"+name, "", 200); a.at("status.phase") != "Ready" {
				return a.text
			}
			return ""
		})
	}
	for path, body := range map[string]string{
		"/projects/shop/databases":    `{"name":"orders","shape":"highly-available",` + small + `}`,
		"/projects/finance/databases": `{"name":"ledger",` + small + `}`,
		"/projects/tune/databases":    `{"name":"tuned",` + small + `}`,
	} {
		w.must(t, "key-admin", "POST", path, body, 201)
	}
	w.must(t, "key-member", "POST", "/projects/shop/databases", `{"name":"slow-search","flavor":"vector",`+small+`}`, 201)

	for month, use := range map[time.Month]history.Usage{time.October: {Databases: 9, CPUMillis: 2500, MemoryBytes: 5 << 30, StorageBytes: 60 << 30}, time.November: {Databases: 60, CPUMillis: 31500, MemoryBytes: 63 << 30, StorageBytes: 3 << 40}} {
		if err := w.records.SaveUsage(t.Context(), time.Date(2026, month, 5, 0, 0, 0, 0, time.UTC), use); err != nil {
			t.Fatal(err)
		}
	}
	w.browse(t, "--grep-invert", "@fresh")
}

// TestSetup starts with what the Helm installation leaves, and nothing else.
func TestSetup(t *testing.T) {
	w := consoleWorld(t)
	eventually(t, "the first project", func() string {
		if a := w.call(t, "key-admin", "GET", "/projects/default", ""); a.at("status.phase") != "Ready" {
			return a.text
		}
		return ""
	})
	w.browse(t, "--grep", "@fresh")
}

// consoleWorld is a site with the console, and databases that run.
func consoleWorld(t *testing.T) *world {
	t.Helper()
	if _, err := os.Stat(dist + "/index.html"); err != nil {
		t.Fatal("the console is not built; run make test-browser")
	}
	w := newWorld(t)
	w.mux.Handle("/", console(t))
	if err := cnpgv1.AddToScheme(w.kube.Scheme()); err != nil {
		t.Fatal(err)
	}
	go w.operate(t)
	return w
}

// browse runs the browser tests that the arguments choose.
func (w *world) browse(t *testing.T, which ...string) {
	t.Helper()
	t.Logf("the console is at %s; accounts: admin, owner, member, viewer, outsider", w.url)
	if os.Getenv("HOLD") != "" {
		<-t.Context().Done()
	}
	args := append([]string{"playwright", "test", "--pass-with-no-tests", "--output", "test-results/" + t.Name()}, which...)
	run := exec.CommandContext(t.Context(), "npx", append(args, strings.Fields(os.Getenv("ARGS"))...)...)
	run.Dir, run.Stdout, run.Stderr = "../../console", os.Stdout, os.Stderr
	run.Env = append(os.Environ(), "CONSOLE_URL="+w.url)
	if err := run.Run(); err != nil {
		t.Error(err)
	}
}

// console serves the files as build/nginx.conf does, with the same content security policy.
func console(t *testing.T) http.Handler {
	t.Helper()
	conf, err := os.ReadFile("../../build/nginx.conf")
	if err != nil {
		t.Fatal(err)
	}
	policy := regexp.MustCompile(`Content-Security-Policy "([^"]+)"`).FindSubmatch(conf)
	if policy == nil {
		t.Fatal("build/nginx.conf has no content security policy")
	}
	index, err := os.ReadFile(dist + "/index.html")
	if err != nil {
		t.Fatal(err)
	}
	files := http.FileServer(http.Dir(dist))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", string(policy[1]))
		if info, err := os.Stat(filepath.Join(dist, filepath.Clean("/"+r.URL.Path))); err != nil || info.IsDir() {
			_, _ = w.Write(index) // Every other address is the console's.
			return
		}
		files.ServeHTTP(w, r)
	})
}

// operate does what CloudNativePG would: databases run a moment after they are asked for. One
// whose name begins with "slow" never does.
func (w *world) operate(t *testing.T) {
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
