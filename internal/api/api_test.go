package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/api"
	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/identity/catalysttest"
	"github.com/splittingatom/isotope/internal/kubetest"
	"github.com/splittingatom/isotope/internal/objectstore/storetest"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/pgtest"
	"github.com/splittingatom/isotope/internal/prometheus"
	"github.com/splittingatom/isotope/internal/signin"
)

func TestTheDescriptionIsUpToDate(t *testing.T) {
	want, err := api.Description()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../docs/api/openapi.yaml")
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("docs/api/openapi.yaml is not what the server says (%v); run make generate", err)
	}
}

// world is an installation with everything real but Catalyst, the object store and the
// databases themselves. The API server has only the permissions the chart gives it.
type world struct {
	url      string
	catalyst *catalysttest.Catalyst
	kube     client.Client
	log      *safeBuffer
	records  *history.Store
	server   *pgtest.Operator
	mux      *http.ServeMux
	stores   *storetest.Memory
}

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *safeBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func newWorld(t *testing.T) *world {
	t.Helper()
	cluster := kubetest.StartWithAdmission(t)
	records, err := history.Open(t.Context(), pgtest.Start(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(records.Close)
	w := &world{mux: http.NewServeMux(), catalyst: catalysttest.New(t), kube: cluster.Client, log: &safeBuffer{}, records: records, server: pgtest.StartOperator(t), stores: &storetest.Memory{}}
	// Before anything reads the scheme beside it.
	if err := cnpgv1.AddToScheme(w.kube.Scheme()); err != nil {
		t.Fatal(err)
	}
	log, stores := slog.New(slog.NewTextHandler(w.log, nil)), w.stores
	q := func(s string) *resource.Quantity { v := resource.MustParse(s); return &v }
	ten := int32(10)
	hook := webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir})
	manager, err := controller.New(cluster.AsController(t), controller.Options{Namespace: "isotope-system", DefaultProject: "default", Webhook: hook, Engines: engine.NewSet(postgres.New(postgres.WithMonitoring(), postgres.WithConnection(w.server.Open), postgres.WithExternal(postgres.External{Domain: "db.example.com", Port: 443, EntryPoint: "websecure", Namespace: "kube-system"}))),
		OpenStore: stores.Open, History: records, LogOperations: true, API: &rbacv1.Subject{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: "isotope-api"}, Settle: time.Millisecond, Passes: time.Second, Limits: v1alpha1.PlatformSettingsSpec{DefaultQuota: v1alpha1.Quota{CPU: q("4"), Memory: q("8Gi"), Storage: q("100Gi"), Databases: &ten}}, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan error, 1)
	go func() { done <- manager.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	scheme, err := api.Scheme()
	if err != nil {
		t.Fatal(err)
	}
	own, err := client.New(cluster.AsAPI(t), client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(w.mux)
	w.url = "http://" + server.Listener.Addr().String()
	w.catalyst.Set(func(c *catalysttest.Catalyst) { c.Resource = w.url })
	catalyst := w.catalyst.Client(t)
	authenticator := identity.NewAuthenticator(catalyst, records)
	signIn, err := signin.New(w.url, catalyst, authenticator, records, log)
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := prometheus.New(w.prometheus(t))
	if err != nil {
		t.Fatal(err)
	}
	api.Register(w.mux, api.Options{Client: own, Prometheus: metrics, Engines: engine.NewSet(postgres.New(postgres.WithConnection(w.server.Open), postgres.WithLogin(w.server.Login), postgres.WithLogs(podLogs))), Namespace: "isotope-system", Authenticator: authenticator, SignIn: signIn, Tokens: records, History: records, LogAudit: true, OpenStore: stores.Open, ExternalAccess: true, Log: log})
	server.Start()
	t.Cleanup(server.Close)

	w.catalyst.Set(func(c *catalysttest.Catalyst) {
		for id, groups := range map[string][]string{"admin": {identity.AdministratorsGroup}, "owner": {"Shop Leads"}, "member": {"Shop"}, "member2": {"Shop"}, "viewer": {"Support"}, "outsider": {"Sales"}} {
			c.People[id] = &catalysttest.Person{ID: id, Name: "Person " + id, Email: id + "@example.com", Groups: groups}
			c.Credentials["key-"+id] = catalysttest.Credential{TokenType: "personal_key", PersonID: id}
		}
	})
	eventually(t, "the admission check and the presets", func() string {
		if err := hook.StartedChecker()(nil); err != nil {
			return err.Error()
		}
		if err := w.kube.Get(t.Context(), client.ObjectKey{Name: "large"}, &v1alpha1.ComputePreset{}); err != nil {
			return err.Error()
		}
		return ""
	})
	go w.countQuotas(t.Context())
	return w
}

// countQuotas does what Kubernetes' quota controller does, which does not run here.
func (w *world) countQuotas(ctx context.Context) {
	for ctx.Err() == nil {
		var quotas corev1.ResourceQuotaList
		_ = w.kube.List(ctx, &quotas)
		for _, quota := range quotas.Items {
			quota.Status = corev1.ResourceQuotaStatus{Hard: quota.Spec.Hard, Used: corev1.ResourceList{}}
			for name := range quota.Spec.Hard {
				quota.Status.Used[name] = resource.Quantity{}
			}
			_ = w.kube.Status().Update(ctx, &quota)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// finish has every operation on the database "mine" be over. Nothing runs here.
func (w *world) finish(t *testing.T) {
	t.Helper()
	eventually(t, "the operations on mine", func() string {
		var backups v1alpha1.BackupList
		if err := w.kube.List(t.Context(), &backups, client.InNamespace("iso-shop")); err != nil {
			return err.Error()
		}
		for _, b := range backups.Items {
			if b.Spec.Database == "mine" && b.Status.Phase != v1alpha1.PhaseFailed {
				b.Status.Phase = v1alpha1.PhaseFailed
				if err := w.kube.Status().Update(t.Context(), &b); err != nil {
					return err.Error()
				}
			}
		}
		var db v1alpha1.Database
		if err := w.kube.Get(t.Context(), client.ObjectKey{Namespace: "iso-shop", Name: "mine"}, &db); err != nil {
			return err.Error()
		}
		last := db.Status.LastOperation
		if last == nil || last.Name != operation.Change(&db, db.Generation) {
			return "it has not begun"
		}
		last.Phase = v1alpha1.OperationSucceeded
		if err := w.kube.Status().Update(t.Context(), &db); err != nil {
			return err.Error()
		}
		return ""
	})
}

func eventually(t *testing.T, what string, check func() string) {
	t.Helper()
	within(t, 30*time.Second, what, check)
}

func within(t *testing.T, limit time.Duration, what string, check func() string) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		problem := check()
		if problem == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited %s for %s: %s", limit, what, problem)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// answer is what the server said.
type answer struct {
	status int
	text   string
	body   map[string]any
}

// at reads a value, such as "error.message".
func (a answer) at(path string) any {
	var v any = a.body
	for _, part := range strings.Split(path, ".") {
		m, _ := v.(map[string]any)
		v = m[part]
	}
	return v
}

func (a answer) fields() string {
	var names []string
	fields, _ := a.at("error.fields").([]any)
	for _, f := range fields {
		names = append(names, f.(map[string]any)["field"].(string))
	}
	return strings.Join(names, ",")
}

func (w *world) call(t *testing.T, credential, method, path, body string) answer {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, w.url+"/api/v1"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if credential != "" {
		request.Header.Set("Authorization", "Bearer "+credential)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	text, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	a := answer{status: response.StatusCode, text: string(text)}
	if len(text) > 0 {
		if err := json.Unmarshal(text, &a.body); err != nil {
			t.Fatalf("%s %s: %q is not JSON", method, path, text)
		}
	}
	if a.status >= 400 && (a.at("error.code") == nil || a.at("error.message") == "") {
		t.Errorf("%s %s: a refusal without a code or message: %s", method, path, text)
	}
	return a
}

func (w *world) must(t *testing.T, credential, method, path, body string, status int) answer {
	t.Helper()
	a := w.call(t, credential, method, path, body)
	if a.status != status {
		t.Fatalf("%s %s as %s: %d %s; want %d", method, path, credential, a.status, a.text, status)
	}
	return a
}

const (
	goodStore = `{"name":"main","bucket":"backups","keys":{"accessKeyId":"good","secretAccessKey":"good"}}`
	small     = `"preset":"small","storage":"1Gi","postgres":{"version":"18"}`
)

func TestAPI(t *testing.T) {
	w := newWorld(t)

	t.Run("a caller without a valid credential", func(t *testing.T) {
		w.must(t, "", "GET", "/projects", "", 401)
		w.must(t, "nonsense", "GET", "/projects", "", 401)
		if a := w.must(t, "", "GET", "/openapi.json", "", 200); a.at("info.title") != "Isotope" {
			t.Errorf("the description: %.200s", a.text)
		}
		if a := w.must(t, "key-admin", "GET", "/nowhere", "", 404); !strings.Contains(a.text, "openapi.json") {
			t.Error(a.text)
		}
	})

	t.Run("an administrator sets up a project", func(t *testing.T) {
		bad := w.must(t, "key-admin", "POST", "/object-stores", strings.Replace(goodStore, `"secretAccessKey":"good"`, `"secretAccessKey":"wr0ng-secret"`, 1), 422)
		if !strings.Contains(bad.text, "does not accept these keys") || strings.Contains(bad.text, "wr0ng") {
			t.Error(bad.text)
		}
		// A malformed request must not have its values repeated either.
		if a := w.must(t, "key-admin", "POST", "/object-stores", `{"name":"main","bucket":"b","keys":{"accessKeyId":"good","secretAccessKey":["wr0ng-secret"]}}`, 422); strings.Contains(a.text, "wr0ng") || a.fields() == "" {
			t.Error(a.text)
		}
		if a := w.must(t, "key-admin", "POST", "/object-stores", goodStore, 201); strings.Contains(a.text, "good") {
			t.Error(a.text)
		}
		w.must(t, "key-admin", "PUT", "/object-stores/main/keys", `{"accessKeyId":"good","secretAccessKey":"wr0ng-secret"}`, 422)
		w.must(t, "key-admin", "PUT", "/object-stores/main/keys", `{"accessKeyId":"good","secretAccessKey":"good"}`, 204)
		w.must(t, "key-admin", "POST", "/projects", `{"name":"shop","objectStore":"main","groups":{"owners":["Shop Leads"],"members":["Shop"],"viewers":["Support"]}}`, 201)
		// Its namespace takes a moment.
		early := w.call(t, "key-owner", "POST", "/projects/shop/databases", `{"name":"early",`+small+`,"deletionProtection":false}`)
		switch {
		case early.status == 201: // Everything was there already.
			eventually(t, "early to be deleted", func() string {
				if a := w.call(t, "key-owner", "DELETE", "/projects/shop/databases/early", ""); a.status != 404 {
					return a.text
				}
				return ""
			})
		case strings.Contains(early.text, "does not exist") || !strings.Contains(early.text, "still being") && !strings.Contains(early.text, "is not working"):
			t.Errorf("got %d %s", early.status, early.text)
		}
		if a := w.must(t, "key-admin", "POST", "/projects", `{"name":"shop"}`, 409); a.at("error.code") != "conflict" {
			t.Error(a.text)
		}
		if a := w.must(t, "key-admin", "POST", "/projects", `{"name":"Shop 2"}`, 422); a.fields() != "name" || !strings.Contains(a.text, "lowercase letters, digits and dashes") {
			t.Error(a.text)
		}
		eventually(t, "the project and store", func() string {
			p, stores := w.call(t, "key-owner", "GET", "/projects/shop", ""), w.call(t, "key-admin", "GET", "/object-stores", "")
			if p.at("status.reason") != "Ready" || !strings.Contains(stores.text, `"phase":"Ready"`) {
				return p.text + stores.text
			}
			return ""
		})
	})

	t.Run("who may do what", func(t *testing.T) {
		w.must(t, "key-member", "POST", "/projects/shop/databases", `{"name":"mine",`+small+`}`, 201)
		order := []string{"admin", "owner", "member", "member2", "viewer", "outsider"}
		for _, test := range []struct {
			method, path, body string
			// want has a status for each of order. member created the database "mine".
			want []int
		}{
			{"GET", "/projects/shop", "", []int{200, 200, 200, 200, 200, 404}},
			{"GET", "/projects/shop/databases", "", []int{200, 200, 200, 200, 200, 404}},
			{"GET", "/projects/shop/databases/mine", "", []int{200, 200, 200, 200, 200, 404}},
			{"GET", "/projects/shop/databases/none", "", []int{404, 404, 404, 404, 404, 404}},
			{"GET", "/projects/shop/backups", "", []int{200, 200, 200, 200, 200, 404}},
			{"PATCH", "/projects/shop/databases/mine", `{"backup":{"retentionDays":8}}`, []int{200, 200, 200, 403, 403, 404}},
			{"POST", "/projects/shop/backups", `{"name":"by-%s","database":"mine"}`, []int{201, 201, 201, 403, 403, 404}},
			{"DELETE", "/projects/shop/backups/by-admin", "", []int{0, 0, 0, 403, 403, 404}},
			{"POST", "/projects/shop/databases", `{"name":"x-%s","preset":"none","storage":"1Gi","postgres":{"version":"18"}}`, []int{422, 422, 422, 422, 403, 404}},
			{"DELETE", "/projects/shop/databases/mine", "", []int{0, 0, 0, 403, 403, 404}},
			// It has no backup yet, which whoever may copy it is told.
			{"POST", "/projects/shop/restores", `{"name":"copy-%s","database":"mine"}`, []int{422, 422, 422, 403, 403, 404}},
			{"GET", "/projects/shop/restores", "", []int{200, 200, 200, 200, 200, 404}},
			{"PATCH", "/projects/shop", `{"maintenanceWindow":{"day":"monday","startUTC":"03:00"}}`, []int{200, 200, 403, 403, 403, 404}},
			{"PATCH", "/projects/shop", `{"quota":{"cpu":"5"}}`, []int{200, 403, 403, 403, 403, 404}},
			{"PATCH", "/projects/shop", `{"objectStore":"main"}`, []int{200, 403, 403, 403, 403, 404}},
			{"GET", "/projects/shop/databases/mine/credentials", "", []int{200, 200, 200, 200, 200, 404}},
			{"POST", "/projects/shop/databases/mine/credentials", `{"name":"by-%s","access":"owner","application":{"namespace":"closed"}}`, []int{422, 422, 422, 403, 403, 404}},
			{"POST", "/projects/shop/databases/mine/personal-credentials", `{"access":"owner"}`, []int{0, 0, 0, 403, 403, 404}},
			{"GET", "/namespaces", "", []int{200, 200, 200, 200, 200, 200}},
			{"GET", "/namespaces?all=true", "", []int{200, 403, 403, 403, 403, 403}},
			{"PUT", "/namespaces/default", "", []int{200, 403, 403, 403, 403, 403}},
			{"DELETE", "/namespaces/default", "", []int{204, 403, 403, 403, 403, 403}},
			{"DELETE", "/projects/shop", "", []int{422, 403, 403, 403, 403, 404}},
			{"POST", "/projects", `{"name":"by-%s"}`, []int{201, 403, 403, 403, 403, 403}},
			{"GET", "/presets", "", []int{200, 200, 200, 200, 200, 200}},
			{"GET", "/catalog", "", []int{200, 200, 200, 200, 200, 200}},
			{"PUT", "/presets/tiny", `{"cpu":"100m","memory":"512Mi","postgres":{"sharedBuffers":"64Mi","effectiveCacheSize":"256Mi","workMem":"2Mi","maintenanceWorkMem":"16Mi","maxConnections":50}}`, []int{200, 403, 403, 403, 403, 403}},
			{"GET", "/parameters", "", []int{200, 200, 200, 200, 200, 200}},
			{"PUT", "/parameters", `{"items":[{"name":"statement_timeout","type":"duration","max":"1h"},{"name":"jit","type":"boolean"},{"name":"max_worker_processes","type":"integer","restartRequired":true}]}`, []int{200, 403, 403, 403, 403, 403}},
			{"GET", "/settings", "", []int{200, 200, 200, 200, 200, 200}},
			{"GET", "/usage", "", []int{200, 403, 403, 403, 403, 403}},
			{"PUT", "/settings", `{}`, []int{200, 403, 403, 403, 403, 403}},
			{"PUT", "/catalog", `{"versions":[]}`, []int{0, 403, 403, 403, 403, 403}},
			{"DELETE", "/presets/tiny", "", []int{204, 403, 403, 403, 403, 403}},
			{"GET", "/object-stores", "", []int{200, 403, 403, 403, 403, 403}},
			{"POST", "/object-stores", goodStore, []int{409, 403, 403, 403, 403, 403}},
			{"PUT", "/object-stores/main/keys", `{"accessKeyId":"good","secretAccessKey":"good"}`, []int{204, 403, 403, 403, 403, 403}},
			{"DELETE", "/object-stores/main", "", []int{422, 403, 403, 403, 403, 403}},
		} {
			for i, person := range order {
				if test.want[i] == 0 {
					continue // It would take away what the next lines need.
				}
				if test.method == "PATCH" && test.path == "/projects/shop/databases/mine" {
					w.finish(t)
				}
				if a := w.call(t, "key-"+person, test.method, test.path, strings.ReplaceAll(test.body, "%s", person)); a.status != test.want[i] {
					t.Errorf("%s %s %s as %s: %d %s; want %d", test.method, test.path, test.body, person, a.status, a.text, test.want[i])
				}
			}
		}
		for person, want := range map[string]int{"admin": 1, "viewer": 1, "outsider": 0} {
			if a := w.must(t, "key-"+person, "GET", "/databases", "", 200); len(a.body["items"].([]any)) != want {
				t.Errorf("%s sees %s", person, a.text)
			}
		}
	})

	t.Run("a refusal names the field and what would be accepted", func(t *testing.T) {
		w.finish(t)
		for _, test := range []struct{ method, path, body, field, says string }{
			{"POST", "", `{"name":"n","preset":"huge","storage":"1Gi","postgres":{"version":"18"}}`, "preset", "the presets are: large, medium, small"},
			{"POST", "", `{"name":"n","preset":"small","storage":"1Gi","postgres":{"version":"17"}}`, "postgres.version", "the published versions are: 18, 19"},
			{"POST", "", `{"name":"n","preset":"small","storage":"1Gi","postgres":{"version":"18","extensions":["plperl"]}}`, "postgres.extensions", "on offer are: amcheck, "},
			{"POST", "", `{"name":"n","preset":"small","storage":"1Gi","postgres":{"version":"18","parameters":{"statement_timeout":"2d"}}}`, "postgres.parameters", "it takes a duration with its unit"},
			{"POST", "", `{"name":"n","preset":"small","storage":"1Gi","postgres":{"version":"18","parameters":{"wal_level":"minimal"}}}`, "postgres.parameters", "is locked"},
			{"POST", "", `{"name":"n","preset":"small","storage":"1Gi","postgres":{"version":"18","extensions":["pgrouting"]}}`, "postgres.extensions", `needs "postgis"; enable or disable both`},
			{"POST", "", `{"name":"n","preset":"small","storage":"big","postgres":{"version":"18"}}`, "storage", "give an amount such as 10Gi"},
			{"POST", "", `{"name":"n","preset":"small","storage":"1Gi","shape":"round","postgres":{"version":"18"}}`, "shape", "single, highly-available"},
			{"POST", "", `{"name":"n","preset":"small","postgres":{"version":"18"}}`, "storage", "it is needed"},
			{"POST", "", `{"name":"n",` + small + `,"colour":"red"}`, "colour", "unexpected property"},
			{"POST", "", `{"name":"n",` + small + `,"exposure":{"external":true}}`, "exposure", "at least one entry in allowedAddresses"},
			{"POST", "", `{"name":"n","preset":"large","shape":"highly-available","readReplicas":2,"storage":"1Gi","postgres":{"version":"18"}}`, "", "CPU: 8 requested, 4500m available of 5"},
			{"POST", "", `{"name":"No Capitals",` + small + `}`, "name", ""},
			{"PATCH", "/mine", `{"storage":"500Mi"}`, "storage", "storage cannot shrink: it is 1Gi, and 500Mi was requested"},
			{"PATCH", "/mine", `{"backup":{"retentionDays":99}}`, "backup.retentionDays", "at most 35 days"},
			{"POST", "", `not json`, "", "the body is not valid JSON"},
		} {
			a := w.call(t, "key-owner", test.method, "/projects/shop/databases"+test.path, test.body)
			if a.status < 400 || a.status > 422 || a.at("error.code") != "invalid" || a.fields() != test.field || !strings.Contains(a.at("error.message").(string), test.says) {
				t.Errorf("%s: %d %s\nwant field %q and %q", test.body, a.status, a.text, test.field, test.says)
			}
			if strings.Contains(a.text, "admission webhook") || strings.Contains(a.text, "isotope.splittingatom.io") {
				t.Errorf("it speaks of Kubernetes: %s", a.text)
			}
		}
	})

	t.Run("an administrator sets the limits of the installation", func(t *testing.T) {
		w.finish(t)
		inForce := func(retention, databases float64) {
			t.Helper()
			eventually(t, "the limits", func() string {
				a, p := w.must(t, "key-viewer", "GET", "/settings", "", 200), w.must(t, "key-owner", "GET", "/projects/shop", "", 200)
				if a.at("inForce.maxRetentionDays") != retention || a.at("inForce.keepAuditDays") != 730.0 || p.at("quota.databases") != databases || p.at("quota.cpu") != "5" {
					return a.text + p.text
				}
				return ""
			})
		}
		inForce(35, 10)
		a := w.must(t, "key-admin", "PUT", "/settings", `{"maxRetentionDays":5,"credentialHours":2,"defaultQuota":{"databases":6}}`, 200)
		if a.at("own.maxRetentionDays") != 5.0 || a.at("own.keepAuditDays") != nil {
			t.Error(a.text)
		}
		inForce(5, 6)
		if p := w.must(t, "key-owner", "GET", "/projects/shop", "", 200); p.at("ownQuota.cpu") != "5" || p.at("ownQuota.databases") != nil {
			t.Error(p.text)
		}
		// What it has already may stay, and a new one is within the limit without being asked.
		if a := w.must(t, "key-owner", "PATCH", "/projects/shop/databases/mine", `{"backup":{"retentionDays":9}}`, 422); !strings.Contains(a.text, "at most 5 days") {
			t.Error(a.text)
		}
		if a := w.must(t, "key-owner", "POST", "/projects/shop/databases", `{"name":"brief",`+small+`}`, 201); a.at("backup.retentionDays") != 5.0 {
			t.Error(a.text)
		}
		for body, says := range map[string]string{
			`{"credentialHours":200}`:                 "lower the first or raise the second",
			`{"maxRetentionDays":0}`:                  "",
			`{"defaultQuota":{"memory":"a lot"}}`:     "give an amount such as 10Gi",
			`{"maxCredentialHours":4,"colour":"red"}`: "unexpected property",
		} {
			if a := w.must(t, "key-admin", "PUT", "/settings", body, 422); !strings.Contains(a.text, says) || a.fields() == "" {
				t.Errorf("%s: %s", body, a.text)
			}
		}
		w.must(t, "key-admin", "PUT", "/settings", `{}`, 200)
		inForce(35, 10)
		if a := w.must(t, "key-admin", "GET", "/audit?limit=20", "", 200); !strings.Contains(a.text, "maxRetentionDays: 5; credentialHours: 2; quota:") {
			t.Error(a.text)
		}
		eventually(t, "brief to be deleted", func() string {
			if a := w.call(t, "key-owner", "DELETE", "/projects/shop/databases/brief", ""); a.status != 202 && a.status != 404 {
				return a.text
			}
			return ""
		})
	})

	t.Run("a preview says whether the database restarts, and changes nothing", func(t *testing.T) {
		for _, test := range []struct {
			body, operation, changes string
			because                  []string
		}{
			{`{"postgres":{"extensions":["vector","citext"]}}`, "update", "postgres.extensions: none → vector, citext", []string{`the extension "vector" is added to the server or taken from it`}},
			{`{"postgres":{"extensions":["citext"]}}`, "update", "postgres.extensions: none → citext", nil},
			{`{"preset":"medium"}`, "resize", "preset: small → medium", []string{"the memory settings change"}},
			{`{"storage":"3Gi"}`, "resize", "storage: 1Gi → 3Gi", nil},
			{`{"state":"stopped","preset":"medium"}`, "stop", "state: running → stopped; preset: small → medium", nil},
			{`{"postgres":{"parameters":{"jit":"off","max_worker_processes":"20"}}}`, "update", "postgres.parameters: jit, max_worker_processes", []string{`the parameter "max_worker_processes" is read only when Postgres starts`}},
			{`{"postgres":{"parameters":{"jit":"off"}}}`, "update", "postgres.parameters: jit", nil},
			{`{}`, "", "", nil},
		} {
			a := w.must(t, "key-member", "POST", "/projects/shop/databases/mine/preview", test.body, 200)
			because, _ := a.body["because"].([]any)
			said := make([]string, len(because))
			for i, b := range because {
				said[i] = b.(string)
			}
			operation, _ := a.body["operation"].(string)
			if operation != test.operation || a.at("changes") != test.changes || a.at("restarts") != (len(test.because) > 0) || !slices.Equal(said, test.because) {
				t.Errorf("%s: %s", test.body, a.text)
			}
		}
		if a := w.must(t, "key-member", "POST", "/projects/shop/databases/mine/preview", `{"storage":"900Gi"}`, 422); !strings.Contains(a.text, "available of 100Gi") {
			t.Error(a.text)
		}
		w.must(t, "key-viewer", "POST", "/projects/shop/databases/mine/preview", `{}`, 403)
		if a := w.must(t, "key-member", "GET", "/projects/shop/databases/mine", "", 200); a.at("storage") != "1Gi" || a.at("preset") != "small" || a.at("operation.phase") != "Succeeded" {
			t.Error(a.text)
		}
	})

	t.Run("a minor upgrade is put off, and applied at once", func(t *testing.T) {
		const upgrade = "/projects/shop/databases/mine/upgrade"
		if a := w.must(t, "key-member", "POST", upgrade, "", 409); !strings.Contains(a.text, "there is no upgrade") {
			t.Error(a.text)
		}
		var catalogs v1alpha1.PostgresCatalogList
		if err := w.kube.List(t.Context(), &catalogs); err != nil || len(catalogs.Items) != 1 {
			t.Fatal(len(catalogs.Items), err)
		}
		publish := func(change func(*v1alpha1.PostgresVersion)) {
			t.Helper()
			catalog := &catalogs.Items[0]
			for i := range catalog.Spec.Versions {
				if v := &catalog.Spec.Versions[i]; v.Major == "18" {
					change(v)
				}
			}
			if err := w.kube.Update(t.Context(), catalog); err != nil {
				t.Fatal(err)
			}
		}
		var was v1alpha1.PostgresVersion
		publish(func(v *v1alpha1.PostgresVersion) { was, v.Version, v.Image = *v, "18.90", "example.com/postgres:18.90" })
		var a answer
		looks := 0
		eventually(t, "the upgrade", func() string {
			if looks++; looks%20 == 1 { // The controller looks by itself every minute.
				var db v1alpha1.Database
				if err := w.kube.Get(t.Context(), client.ObjectKey{Namespace: "iso-shop", Name: "mine"}, &db); err != nil {
					return err.Error()
				}
				before := db.DeepCopy()
				metav1.SetMetaDataAnnotation(&db.ObjectMeta, "example.com/look", strconv.Itoa(looks))
				if err := w.kube.Patch(t.Context(), &db, client.MergeFrom(before)); err != nil {
					return err.Error()
				}
			}
			if a = w.must(t, "key-viewer", "GET", "/projects/shop/databases/mine", "", 200); a.body["upgrade"] == nil {
				return a.text
			}
			return ""
		})
		if a.at("upgrade.version") != "18.90" {
			t.Error(a.text)
		}
		limit, err := time.Parse(time.RFC3339, a.at("upgrade.deferrableUntil").(string))
		if err != nil || limit.After(time.Now().AddDate(0, 0, 28)) {
			t.Errorf("it can be put off until %s, %v", limit, err)
		}
		off := func(until time.Time) string { return `{"until":"` + until.Format(time.RFC3339) + `"}` }
		for _, path := range []string{upgrade, upgrade + "/deferral"} {
			w.must(t, "key-viewer", "POST", path, off(limit), 403)
		}
		if a := w.must(t, "key-member", "POST", upgrade+"/deferral", off(limit.Add(time.Minute)), 422); !strings.Contains(a.text, "can be put off until "+limit.Format(time.RFC3339)) {
			t.Error(a.text)
		}
		a = w.must(t, "key-member", "POST", upgrade+"/deferral", off(limit), 200)
		if got, err := time.Parse(time.RFC3339, a.at("upgradeNotBefore").(string)); err != nil || !got.Equal(limit) {
			t.Error(a.text)
		}
		w.finish(t)
		a = w.must(t, "key-owner", "POST", upgrade, "", 200)
		if a.at("operation.type") != "minor-upgrade" || a.body["upgradeNotBefore"] != nil {
			t.Error(a.text)
		}
		w.finish(t)
		publish(func(v *v1alpha1.PostgresVersion) { *v = was })
	})

	t.Run("a major upgrade is checked, rehearsed and asked for", func(t *testing.T) {
		const mine = "/projects/shop/databases/mine"
		w.must(t, "key-viewer", "POST", mine+"/upgrade-checks", `{"version":"19"}`, 403)
		w.must(t, "key-member", "POST", mine+"/upgrade-checks", `{"version":"19.1"}`, 422)
		// Nothing runs here, and that stands in the way.
		checked := w.must(t, "key-member", "POST", mine+"/upgrade-checks", `{"version":"19"}`, 201)
		if checked.at("to") != "19" || checked.at("status.phase") != "Failed" || !strings.Contains(checked.text, "is not running as it should") || checked.body["operation"] != nil {
			t.Error(checked.text)
		}
		path := mine + "/upgrade-checks/" + checked.at("id").(string)
		if a := w.must(t, "key-viewer", "GET", path, "", 200); a.text != checked.text {
			t.Error(a.text)
		}
		w.must(t, "key-outsider", "GET", path, "", 404)
		w.must(t, "key-viewer", "GET", mine+"/upgrade-checks/nowhere", "", 404)
		rehearsed := w.must(t, "key-member", "POST", mine+"/upgrade-checks", `{"version":"19","rehearse":true}`, 201)
		if rehearsed.at("operation.type") != "upgrade-rehearsal" || rehearsed.at("rehearse") != true {
			t.Error(rehearsed.text)
		}
		eventually(t, "the operation of the rehearsal", func() string {
			a := w.call(t, "key-viewer", "GET", "/projects/shop/operations/"+rehearsed.at("operation.name").(string), "")
			if a.status != 200 || a.at("phase") != "Failed" || a.at("requester.id") != "member" {
				return a.text
			}
			return ""
		})
		if a := w.must(t, "key-viewer", "GET", mine+"/upgrade-checks", "", 200); len(a.body["items"].([]any)) != 2 {
			t.Error(a.text)
		}
		for version, want := range map[string]string{"17": "an upgrade goes to a later version", "19": "is not running as it should", "20": "Postgres 20 is not published"} {
			if a := w.must(t, "key-member", "POST", mine+"/major-upgrade", `{"version":"`+version+`"}`, 422); !strings.Contains(a.text, want) {
				t.Error(a.text)
			}
		}
		if a := w.must(t, "key-member", "POST", mine+"/major-upgrade", `{"version":"18"}`, 409); !strings.Contains(a.text, "runs Postgres 18 already") {
			t.Error(a.text)
		}
		w.must(t, "key-member2", "POST", mine+"/major-upgrade", `{"version":"19"}`, 403)
	})

	t.Run("a database is changed, stopped and deleted", func(t *testing.T) {
		a := w.must(t, "key-member", "PATCH", "/projects/shop/databases/mine", `{"storage":"2Gi","state":"stopped","storageGrowthLimit":"5Gi"}`, 200)
		if a.at("operation.type") != "stop" || a.at("operation.phase") != "Pending" {
			t.Error(a.text)
		}
		stop := "/projects/shop/operations/" + a.at("operation.name").(string)
		eventually(t, "the operation", func() string {
			return strings.Repeat("not there", b2i(w.call(t, "key-viewer", "GET", stop, "").status != 200))
		})
		if o := w.must(t, "key-viewer", "GET", stop, "", 200); o.at("requester.id") != "member" || o.at("type") != "stop" || o.at("database") != "mine" {
			t.Error(o.text)
		}
		w.must(t, "key-outsider", "GET", stop, "", 404)
		// One at a time, and the answer says why.
		if busy := w.must(t, "key-member", "PATCH", "/projects/shop/databases/mine", `{"state":"running"}`, 409); busy.at("error.code") != "busy" || !strings.Contains(busy.text, "only one") {
			t.Error(busy.text)
		}
		w.finish(t)
		if a.at("storage") != "2Gi" || a.at("state") != "stopped" || a.at("storageGrowthLimit") != "5Gi" || a.at("backup.retentionDays") != 8.0 || a.at("createdBy.id") != "member" || a.at("canManage") != true {
			t.Error(a.text)
		}
		if a := w.must(t, "key-member", "PATCH", "/projects/shop/databases/mine", `{"storageGrowthLimit":""}`, 200); a.at("storageGrowthLimit") != nil {
			t.Error(a.text)
		}
		w.finish(t)
		if same := w.must(t, "key-member", "PATCH", "/projects/shop/databases/mine", `{"state":"stopped"}`, 200); same.at("operation.phase") != "Succeeded" {
			t.Errorf("a change of nothing is an operation: %s", same.text)
		}
		if a := w.must(t, "key-viewer", "GET", "/projects/shop/databases/mine", "", 200); a.at("canManage") != false {
			t.Error(a.text)
		}
	})

	t.Run("an access token does less than its person", func(t *testing.T) {
		w.must(t, "key-owner", "POST", "/projects/shop/databases", `{"name":"other",`+small+`}`, 201)
		issue := func(as, body string) string {
			return w.must(t, as, "POST", "/tokens", body, 201).at("secret").(string)
		}
		one := issue("key-owner", `{"name":"one","limits":{"project":"shop","database":"mine"},"expiresInDays":1}`)
		reads := issue("key-owner", `{"name":"reads","limits":{"project":"shop","readOnly":true},"expiresInDays":1}`)
		admins := issue("key-admin", `{"name":"narrow","limits":{"project":"shop"},"expiresInDays":1}`)
		for _, test := range []struct {
			token, method, path, body string
			want                      int
		}{
			{one, "GET", "/projects/shop/databases/mine", "", 200},
			{one, "PATCH", "/projects/shop/databases/mine", `{"backup":{"retentionDays":9}}`, 200},
			{one, "GET", "/projects/shop/databases/other", "", 404},
			{one, "PATCH", "/projects/shop/databases/other", `{"backup":{"retentionDays":9}}`, 404},
			{one, "POST", "/projects/shop/databases", `{"name":"n",` + small + `}`, 403},
			{one, "PATCH", "/projects/shop", `{"groups":{}}`, 403},
			{one, "GET", "/projects/default", "", 404},
			{one, "GET", "/projects/shop/audit?database=other", "", 404},
			{one, "GET", "/projects/shop/operations?database=other", "", 404},
			{admins, "GET", "/audit", "", 403},
			{reads, "GET", "/projects/shop/databases/other", "", 200},
			{reads, "PATCH", "/projects/shop/databases/other", `{"backup":{"retentionDays":9}}`, 403},
			{admins, "GET", "/projects/default", "", 404},
			{admins, "GET", "/object-stores", "", 403},
			{admins, "POST", "/projects", `{"name":"more"}`, 403},
			{one, "POST", "/tokens", `{"name":"another","limits":{"project":"shop"},"expiresInDays":1}`, 403},
			{one, "GET", "/tokens", "", 403},
		} {
			if test.method == "PATCH" && test.want == 200 {
				w.finish(t)
			}
			if a := w.call(t, test.token, test.method, test.path, test.body); a.status != test.want {
				t.Errorf("%s %s: %d %s; want %d", test.method, test.path, a.status, a.text, test.want)
			}
		}
		if a := w.must(t, one, "GET", "/databases", "", 200); len(a.body["items"].([]any)) != 1 {
			t.Errorf("a token for one database lists %s", a.text)
		}
		w.must(t, "key-outsider", "POST", "/tokens", `{"name":"x","limits":{"project":"shop"},"expiresInDays":1}`, 404)
		tokens := w.must(t, "key-owner", "GET", "/tokens", "", 200)
		if strings.Contains(tokens.text, "iso_at_") || len(tokens.body["items"].([]any)) != 2 {
			t.Error(tokens.text)
		}
		id := tokens.body["items"].([]any)[0].(map[string]any)["id"].(string)
		w.must(t, "key-admin", "DELETE", "/tokens/"+id, "", 404)
		w.must(t, "key-owner", "DELETE", "/tokens/"+id, "", 204)
		if strings.Contains(w.log.String(), "iso_at_") || strings.Contains(w.log.String(), "wr0ng") {
			t.Error("the log holds a secret")
		}
	})

	t.Run("delete", func(t *testing.T) {
		w.must(t, "key-owner", "POST", "/projects/shop/databases", `{"name":"held","deletionProtection":true,`+small+`}`, 201)
		if a := w.must(t, "key-owner", "DELETE", "/projects/shop/databases/held", "", 409); !strings.Contains(a.text, "turn it off first") {
			t.Error(a.text)
		}
		now := metav1.Now()
		past := &v1alpha1.DeletedDatabase{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-shop", Name: "past", Annotations: map[string]string{api.AnnotationCreatedBy: "member"}}, Spec: v1alpha1.DeletedDatabaseSpec{UID: "12345678-0000", EarliestPoint: &now, LatestPoint: &now,
			Database: v1alpha1.DatabaseSpec{Preset: "small", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}},
			Version:  "18.4", Path: "shop/past-12345678", DeletedAt: metav1.Now(), ExpiresAt: metav1.NewTime(time.Now().Add(time.Hour))}}
		if err := w.kube.Create(t.Context(), past); err != nil {
			t.Fatal(err)
		}
		if a := w.must(t, "key-viewer", "GET", "/projects/shop/deleted-databases", "", 200); !strings.Contains(a.text, `"name":"past"`) || strings.Contains(a.text, "12345678") {
			t.Error(a.text)
		}
		w.must(t, "key-outsider", "GET", "/projects/shop/deleted-databases", "", 404)
		w.must(t, "key-member2", "POST", "/projects/shop/restores", `{"name":"stolen","database":"past"}`, 403)
		w.must(t, "key-owner", "POST", "/projects/shop/restores", `{"name":"held","database":"past"}`, 422)
		made := w.must(t, "key-member", "POST", "/projects/shop/restores", `{"name":"revived","database":"past"}`, 201)
		eventually(t, "the restored database", func() string {
			db := w.call(t, "key-viewer", "GET", "/projects/shop/databases/revived", "")
			if db.status != 200 || db.at("createdBy.id") != "member" || db.at("operation.type") != "restore" {
				return db.text
			}
			return ""
		})
		if r := w.must(t, "key-viewer", "GET", "/projects/shop/restores/"+made.at("id").(string), "", 200); r.at("name") != "revived" || r.at("database") != "past" || r.at("restoredTo") == nil {
			t.Error(r.text)
		}
		if a := w.must(t, "key-owner", "POST", "/projects/shop/databases", `{"name":"past",`+small+`}`, 422); !strings.Contains(a.text, "can still be restored") {
			t.Error(a.text)
		}
		for _, name := range []string{"mine", "other"} {
			a := w.must(t, "key-owner", "DELETE", "/projects/shop/databases/"+name, "", 202)
			if a.at("type") != "delete" || a.at("name") == "" {
				t.Error(a.text)
			}
			eventually(t, name+" to be gone", func() string {
				return strings.Repeat("it is there", b2i(w.call(t, "key-owner", "GET", "/projects/shop/databases/"+name, "").status != 404))
			})
			// Its record outlasts it.
			eventually(t, "the end of the delete", func() string {
				if o := w.call(t, "key-owner", "GET", "/projects/shop/operations/"+a.at("name").(string), ""); o.at("phase") != "Succeeded" || o.at("requester.id") != "owner" {
					return o.text
				}
				return ""
			})
		}
	})

	t.Run("everything that was done or refused is recorded", func(t *testing.T) {
		type entry = map[string]any
		var all []entry
		for path := "/projects/shop/audit?limit=20"; ; {
			a := w.must(t, "key-viewer", "GET", path, "", 200)
			for _, e := range a.body["items"].([]any) {
				all = append(all, e.(entry))
			}
			next, more := a.body["next"].(string)
			if !more {
				break
			}
			path = "/projects/shop/audit?limit=20&before=" + next
		}
		has := func(what string, match func(entry) bool) {
			t.Helper()
			for _, e := range all {
				if match(e) {
					return
				}
			}
			t.Errorf("no entry of %s among %d", what, len(all))
		}
		by := func(e entry, id string) bool { return e["person"].(entry)["id"] == id }
		has("the created database", func(e entry) bool {
			return by(e, "member") && e["action"] == "create-database" && e["database"] == "mine" && e["outcome"] == "done" && e["operation"] != nil && strings.Contains(e["detail"].(string), "preset small")
		})
		has("the stop", func(e entry) bool {
			return by(e, "member") && e["action"] == "update-database" && e["detail"] == "state: running → stopped; storage: 1Gi → 2Gi; storageGrowthLimit: none → 5Gi" && e["outcome"] == "done"
		})
		has("a refused delete", func(e entry) bool {
			return by(e, "viewer") && e["action"] == "delete-database" && e["outcome"] == "refused" && strings.Contains(e["message"].(string), "your role is viewer")
		})
		has("a malformed request", func(e entry) bool { return e["outcome"] == "refused" && e["message"] == "The request was malformed." })
		has("an agent's change", func(e entry) bool {
			return by(e, "owner") && e["agent"] == "one" && e["tokenId"] != nil && e["action"] == "update-database" && e["outcome"] == "done"
		})
		if a := w.must(t, "key-owner", "GET", "/projects/shop/operations", "", 200); !strings.Contains(a.text, `"agent":"one"`) {
			t.Errorf("no operation of the agent: %s", a.text)
		}
		w.must(t, "key-owner", "GET", "/audit", "", 403)
		if a := w.must(t, "key-admin", "GET", "/audit?limit=200", "", 200); !strings.Contains(a.text, `"action":"create-object-store"`) || !strings.Contains(a.text, `"action":"replace-object-store-keys"`) {
			t.Error("the installation's audit lacks the object store")
		}
	})

	t.Run("usage has what is there now, the peak of the month, and the backups of each project", func(t *testing.T) {
		within(t, 90*time.Second, "the usage", func() string {
			a := w.must(t, "key-admin", "GET", "/usage", "", 200)
			peaks, _ := a.body["peaks"].([]any)
			backups, _ := a.body["backups"].([]any)
			if len(peaks) != 1 || len(backups) == 0 {
				return a.text
			}
			if month := peaks[0].(map[string]any)["month"]; month != time.Now().UTC().Format("2006-01") {
				t.Errorf("the month is %v", month)
			}
			return ""
		})
	})

	secrets := w.credentials(t)

	t.Run("no secret is in an operation, an audit entry, the log or an event", func(t *testing.T) {
		var everything strings.Builder
		everything.WriteString(w.log.String())
		show := func(v any, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			text, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			everything.Write(text)
		}
		entries, err := w.records.Audit(t.Context(), history.Page{Limit: 1000})
		show(entries, err)
		operations, err := w.records.Operations(t.Context(), history.Page{Limit: 1000})
		show(operations, err)
		var live v1alpha1.OperationList
		show(&live, w.kube.List(t.Context(), &live))
		var events corev1.EventList
		show(&events, w.kube.List(t.Context(), &events))
		if len(entries) < 50 || len(operations) == 0 || !strings.Contains(w.log.String(), "record=audit") || !strings.Contains(w.log.String(), "record=operation") {
			t.Fatalf("there is too little to look at: %d entries, %d operations", len(entries), len(operations))
		}
		// The secrets of these tests: a wrong key, access tokens, and people's own keys.
		for _, secret := range append(secrets, "wr0ng", "iso_at_", "key-owner", "key-admin", "key-member") {
			if at := strings.Index(everything.String(), secret); at >= 0 {
				t.Errorf("%q is in: …%s…", secret, everything.String()[max(0, at-200):at])
			}
		}
	})

	t.Run("nothing changes while it cannot be recorded", func(t *testing.T) {
		w.records.Close()
		if a := w.must(t, "key-admin", "POST", "/projects", `{"name":"unrecorded"}`, 503); !strings.Contains(a.text, "every change is recorded") {
			t.Error(a.text)
		}
		w.must(t, "key-admin", "GET", "/projects/unrecorded", "", 404)
		w.must(t, "key-admin", "GET", "/projects", "", 200)
	})

	t.Run("nobody gets in while Catalyst does not answer", func(t *testing.T) {
		w.catalyst.Set(func(c *catalysttest.Catalyst) {
			c.Down = true
			c.Credentials["key-late"] = catalysttest.Credential{TokenType: "personal_key", PersonID: "admin"}
		})
		if a := w.must(t, "key-late", "GET", "/me", "", 503); a.at("error.code") != "identity_unavailable" {
			t.Error(a.text)
		}
	})
	if strings.Contains(w.log.String(), "a request failed") {
		for line := range strings.Lines(w.log.String()) {
			if strings.Contains(line, "a request failed") {
				t.Error(line)
			}
		}
	}
}
