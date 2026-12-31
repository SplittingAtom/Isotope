//go:build browser

package api_test

import (
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/mcp"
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
		"connect": shopping,
		"shop":    `{"owners":["Shop Leads"],"members":["Shop"],"viewers":["Support"]}`,
		"finance": `{"owners":["Finance"]}`,
		"people":  `{"owners":["Shop Leads"]}`,
		"spare":   `{}`,
		"watch":   shopping,
		"query":   shopping,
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
		"/projects/connect/databases": `{"name":"desk",` + small + `}`,
		"/projects/query/databases":   `{"name":"till",` + small + `}`,
		"/projects/watch/databases":   `{"name":"seen","shape":"highly-available",` + small + `}`,
	} {
		w.must(t, "key-admin", "POST", path, body, 201)
	}
	// What the operator and the cluster's other users would have made.
	for _, o := range []client.Object{
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-connect", Name: "desk-ca"}, Data: map[string][]byte{"ca.crt": []byte("the authority")}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "storefront"}}, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "not-admitted"}},
	} {
		if err := w.kube.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	w.must(t, "key-admin", "PUT", "/namespaces/storefront", "", 200)
	w.must(t, "key-member", "POST", "/projects/shop/databases", `{"name":"slow-search","flavor":"vector",`+small+`}`, 201)

	w.live(t)
	w.server.Roles(t.Context(), w.kube)
	eventually(t, "the database till", func() string {
		if a := w.call(t, "key-owner", "POST", "/projects/query/databases/till/sql", `{"allowChanges":true,"statement":"create table sales as select n as id, 'lamp ' || n as what, null as note from generate_series(1, 1500) n"}`); a.status != 200 {
			return a.text
		}
		return ""
	})

	for month, use := range map[time.Month]history.Usage{time.October: {Databases: 9, CPUMillis: 2500, MemoryBytes: 5 << 30, StorageBytes: 60 << 30}, time.November: {Databases: 60, CPUMillis: 31500, MemoryBytes: 63 << 30, StorageBytes: 3 << 40}} {
		if err := w.records.SaveUsage(t.Context(), time.Date(2026, month, 5, 0, 0, 0, 0, time.UTC), use); err != nil {
			t.Fatal(err)
		}
	}
	w.browse(t, "--grep-invert", "@fresh|@changes|@journey")
}

// live is what happened to the database "seen": an agent changed it, and an application used it.
func (w *world) live(t *testing.T) {
	t.Helper()
	const seen = "/projects/watch/databases/seen"
	secret, _ := w.must(t, "key-owner", "POST", "/tokens", `{"name":"coding agent","limits":{"project":"watch"},"expiresInDays":1}`, 201).at("secret").(string)
	ready := func() string {
		if a := w.must(t, "key-member", "GET", seen, "", 200); a.at("status.phase") != "Ready" || a.at("operation.phase") != "Succeeded" {
			return a.text
		}
		return ""
	}
	eventually(t, "the database seen", ready)
	w.must(t, secret, "PATCH", seen, `{"storage":"11Gi"}`, 200)
	eventually(t, "what the agent did", ready)

	var app *pgx.Conn
	eventually(t, "a server", func() (problem string) {
		var err error
		if app, err = w.server.As(t.Context(), "seen", "", ""); err != nil {
			problem = err.Error()
		}
		return problem
	})
	defer func() { _ = app.Close(t.Context()) }()
	for _, statement := range []string{"create role cred_shop login", "grant cred_shop to current_user", "set role cred_shop", "select 7 as lamps", "select 8 as lamps",
		"select o.oid, o.relname, o.relnamespace, o.reltype, o.relowner, o.relam, o.relfilenode, o.reltablespace\nfrom pg_class o\njoin pg_namespace n on n.oid = o.relnamespace\nwhere n.nspname = 'pg_catalog'\norder by o.relname\nlimit 10"} {
		if _, err := app.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
}

// TestChanges is about databases that have backups, and upgrades that wait.
func TestChanges(t *testing.T) {
	w := consoleWorld(t)
	w.must(t, "key-admin", "POST", "/object-stores", goodStore, 201)
	eventually(t, "the store", func() string {
		if a := w.must(t, "key-admin", "GET", "/object-stores", "", 200); !strings.Contains(a.text, `"phase":"Ready"`) {
			return a.text
		}
		return ""
	})
	w.must(t, "key-admin", "POST", "/projects", `{"name":"mend","objectStore":"main","groups":{"members":["Shop"],"viewers":["Support"]},"quota":{"cpu":"40","memory":"80Gi","storage":"400Gi","databases":20}}`, 201)
	eventually(t, "the project", func() string {
		if a := w.must(t, "key-admin", "GET", "/projects/mend", "", 200); a.at("status.phase") != "Ready" {
			return a.text
		}
		return ""
	})
	// Two that were there before the last patch release, and so have an upgrade waiting.
	for _, name := range []string{"late", "late-too"} {
		w.must(t, "key-member", "POST", "/projects/mend/databases", `{"name":"`+name+`",`+small+`}`, 201)
	}
	for _, name := range []string{"late", "late-too"} {
		eventually(t, "the database "+name, func() string {
			if a := w.must(t, "key-member", "GET", "/projects/mend/databases/"+name, "", 200); a.at("status.phase") != "Ready" {
				return a.text
			}
			return ""
		})
	}
	var catalog v1alpha1.PostgresCatalog
	if err := w.kube.Get(t.Context(), client.ObjectKey{Name: "default"}, &catalog); err != nil {
		t.Fatal(err)
	}
	for i := range catalog.Spec.Versions {
		if v := &catalog.Spec.Versions[i]; v.Major == "18" {
			v.Version, v.Image = "18.90", "example.com/postgres:18.90"
		}
	}
	if err := w.kube.Update(t.Context(), &catalog); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"garden", "epoch"} {
		w.must(t, "key-member", "POST", "/projects/mend/databases", `{"name":"`+name+`",`+small+`}`, 201)
	}
	w.must(t, "key-member", "POST", "/projects/mend/databases", `{"name":"gone","deletionProtection":false,`+small+`}`, 201)
	w.browse(t, "--grep", "@changes")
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
	agents, err := mcp.New(mcp.Options{API: w.url, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	w.mux.Handle("/mcp", agents)
	w.operate(t)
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
