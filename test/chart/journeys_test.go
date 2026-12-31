//go:build chart

package chart

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/splittingatom/isotope/internal/identity/catalysttest"
)

// front is what an ingress does for Isotope: one address for the console, the API and the MCP
// server. It listens before there is anything behind it, as the installation needs its address.
func front(t *testing.T) (address string, open func(console, api, agents string)) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + listener.Addr().String(), func(console, api, agents string) {
		mux := http.NewServeMux()
		for path, to := range map[string]string{"/": console, "/api/": api, "/mcp": agents} {
			at, err := url.Parse(to)
			if err != nil {
				t.Fatal(err)
			}
			mux.Handle(path, &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(at); r.SetXForwarded(); r.Out.Host = r.In.Host }})
		}
		server := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
		go func() { _ = server.Serve(listener) }()
		t.Cleanup(func() { _ = server.Close() })
	}
}

// journeys is an installation that an administrator has set up, for the people in it.
type journeys struct {
	*site
	address string
}

// enlarge has volumes grow, as the storage of a real cluster does. Here it is a directory, whose
// size nobody enforces.
func (s *site) enlarge(t *testing.T) {
	t.Helper()
	s.kubectl(t, "", "patch", "storageclass", "standard", "-p", `{"allowVolumeExpansion":true}`)
	go func() {
		for t.Context().Err() == nil {
			time.Sleep(2 * time.Second)
			claims, _ := s.run(t, "", "kubectl", "get", "pvc", "-A", "-o", "jsonpath={range .items[*]}{.metadata.namespace}={.metadata.name}={.spec.volumeName}={.spec.resources.requests.storage}={.status.capacity.storage} {end}")
			for _, claim := range strings.Fields(claims) {
				if p := strings.Split(claim, "="); len(p) == 5 && p[4] != "" && p[3] != p[4] {
					size := fmt.Sprintf(`{"capacity":{"storage":%q}}`, p[3])
					_, _ = s.run(t, "", "kubectl", "patch", "pv", p[2], "-p", `{"spec":`+size+`}`)
					_, _ = s.run(t, "", "kubectl", "-n", p[0], "patch", "pvc", p[1], "--subresource=status", "-p", `{"status":`+size+`}`)
				}
			}
		}
	}()
}

// agent is an MCP client with an access token of Isotope, and nothing else.
type agent struct{ session *mcp.ClientSession }

type withToken string

func (k withToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(k))
	return http.DefaultTransport.RoundTrip(r)
}

func (j *journeys) agent(t *testing.T, token string) agent {
	t.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: j.address + "/mcp", HTTPClient: &http.Client{Transport: withToken(token)}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return agent{session}
}

func (a agent) try(ctx context.Context, tool string, in map[string]any) (out map[string]any, text string, err error) {
	r, err := a.session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: in})
	if err != nil {
		return nil, "", err
	}
	if r.IsError {
		said, _ := json.Marshal(r.Content)
		return nil, "", fmt.Errorf("%s was refused: %s", tool, said)
	}
	out, _ = r.StructuredContent.(map[string]any)
	all, _ := json.Marshal(out)
	return out, string(all), nil
}

func (a agent) do(t *testing.T, tool string, in map[string]any) (map[string]any, string) {
	t.Helper()
	out, text, err := a.try(t.Context(), tool, in)
	if err != nil {
		t.Fatal(err)
	}
	return out, text
}

// follow uses a tool and waits for the operation it answers with.
func (a agent) follow(t *testing.T, tool string, in map[string]any) {
	t.Helper()
	began := time.Now()
	out, text := a.do(t, tool, in)
	operation, _ := out["operation"].(map[string]any)
	if operation["name"] == nil {
		t.Fatalf("%s gave no operation: %s", tool, text)
	}
	within(t, 10*time.Minute, tool, func() string {
		now, text, err := a.try(t.Context(), "get_operation", map[string]any{"project": in["project"], "operation": operation["name"]})
		if err != nil {
			return err.Error()
		}
		if now["phase"] == "Failed" {
			t.Fatal(text)
		}
		if now["phase"] != "Succeeded" {
			return text
		}
		return ""
	})
	t.Logf("%s took %s", tool, time.Since(began).Round(time.Second))
}

// TestJourneys does what people and agents do with an installation. Nothing but the product takes
// part, apart from Catalyst, which a stand-in plays.
func TestJourneys(t *testing.T) {
	address, serve := front(t)
	j := &journeys{open(t, "isotope-chart-journeys"), address}
	j.catalyst.Set(func(c *catalysttest.Catalyst) {
		c.Resource = address
		for id, group := range map[string]string{"owner": "Shop Leads", "member": "Shop"} {
			c.People[id] = &catalysttest.Person{ID: id, Name: "Person " + id, Email: id + "@example.com", Groups: []string{group}}
			c.Credentials["key-"+id] = catalysttest.Credential{TokenType: "personal_key", PersonID: id}
		}
	})
	if out, err := j.helm(t, "one"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, j.kubectl(t, "", "get", "pods", "-A"))
	}
	j.enlarge(t)
	serve(j.site.open(t, "isotope-console"), j.site.open(t, "isotope-api"), j.site.open(t, "isotope-mcp"))
	j.api = address + "/api/v1"
	within(t, 30*time.Second, "the API", func() string {
		if status, _, text := j.ask(t, "nobody", "GET", "/me", ""); status != http.StatusUnauthorized {
			return fmt.Sprintf("%d %s", status, text)
		}
		return ""
	})

	// What the administrator does once.
	j.store(t)
	j.kubectl(t, "", "create", "namespace", "web")
	for _, r := range [][3]string{{"POST", "/projects", `{"name":"shop","objectStore":"main","groups":{"owners":["Shop Leads"],"members":["Shop"]}}`}, {"PUT", "/namespaces/web", ""}} {
		within(t, time.Minute, r[1], func() string {
			if status, _, text := j.ask(t, key, r[0], r[1], r[2]); status != http.StatusCreated && status != http.StatusOK {
				return fmt.Sprintf("%d %s", status, text)
			}
			return ""
		})
	}

	t.Run("an agent with an MCP client and nothing else", j.agentAlone)

	if os.Getenv("HOLD") != "" {
		t.Logf("the console is at %s, Catalyst at %s; accounts: admin, owner, member", address, j.catalyst.URL)
		<-t.Context().Done()
	}
}

// connects runs a program in the namespace of an application that has nothing but its Secret.
func (j *journeys) connects(t *testing.T, name, secret, statement string) string {
	t.Helper()
	image := j.kubectl(t, "", "-n", "iso-shop", "get", "pods", "-l", "cnpg.io/podRole=instance", "-o", `jsonpath={.items[0].spec.containers[?(@.name=="postgres")].image}`)
	pod := map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"namespace": "web", "name": name}, "spec": map[string]any{
		"restartPolicy": "Never", "containers": []any{map[string]any{"name": "app", "image": image, "command": []string{"sh", "-c", `exec psql "$URI" -qAt -c "$STATEMENT"`},
			"env": []any{map[string]any{"name": "STATEMENT", "value": statement}, map[string]any{"name": "PGCONNECT_TIMEOUT", "value": "10"},
				map[string]any{"name": "URI", "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": secret, "key": "uri"}}}}}}}}
	text, err := json.Marshal(pod)
	if err != nil {
		t.Fatal(err)
	}
	j.kubectl(t, string(text), "apply", "-f", "-")
	var phase string
	within(t, 3*time.Minute, "the application "+name, func() string {
		phase = j.kubectl(t, "", "-n", "web", "get", "pod", name, "-o", "jsonpath={.status.phase}")
		if phase != "Succeeded" && phase != "Failed" {
			return phase
		}
		return ""
	})
	out := j.kubectl(t, "", "-n", "web", "logs", name)
	j.kubectl(t, "", "-n", "web", "delete", "pod", name, "--wait=false")
	if phase == "Failed" {
		return "failed: " + out
	}
	return out
}

// agentAlone is ac-24.
func (j *journeys) agentAlone(t *testing.T) {
	status, made, text := j.ask(t, "key-member", "POST", "/tokens", `{"name":"coding agent","limits":{"project":"shop"},"expiresInDays":1}`)
	token, _ := made["secret"].(string)
	if status != http.StatusCreated || token == "" {
		t.Fatalf("%d %s", status, text)
	}
	a := j.agent(t, token)
	on := func(more map[string]any) map[string]any {
		out := map[string]any{"project": "shop", "database": "orders"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}

	if _, text := a.do(t, "list_projects", nil); !strings.Contains(text, `"shop"`) {
		t.Fatal(text)
	}
	a.follow(t, "create_database", map[string]any{"project": "shop", "name": "orders", "version": "18", "preset": "small", "storage": "1Gi"})
	if _, text := a.do(t, "list_namespaces", nil); !strings.Contains(text, `"web"`) {
		t.Fatal(text)
	}
	issued, text := a.do(t, "issue_credential", on(map[string]any{"name": "web-app", "access": "read-write", "namespace": "web"}))
	at, _ := issued["application"].(map[string]any)
	if at["secretName"] != "web-app" || at["namespace"] != "web" {
		t.Fatal(text)
	}
	ready := func() string {
		_, text, err := a.try(t.Context(), "list_credentials", on(nil))
		if err != nil {
			return err.Error()
		}
		if !strings.Contains(text, `"phase":"Ready"`) {
			return text
		}
		return ""
	}
	within(t, 2*time.Minute, "the credential", ready)

	a.do(t, "run_sql_write", on(map[string]any{"statement": "create table orders (id int primary key, what text)"}))
	a.do(t, "run_sql_write", on(map[string]any{"statement": "insert into orders values (1, 'lamp'), (2, 'chair')"}))
	if _, text := a.do(t, "run_sql", on(map[string]any{"statement": "select what from orders order by id"})); !strings.Contains(text, `[["lamp"],["chair"]]`) {
		t.Error(text)
	}
	if _, text := a.do(t, "describe_schema", on(nil)); !strings.Contains(text, `"primaryKey":["id"]`) {
		t.Error(text)
	}
	password := func() string {
		return j.kubectl(t, "", "-n", "web", "get", "secret", "web-app", "-o", "go-template={{.data.password | base64decode}}")
	}
	was := password()
	if got := j.connects(t, "before", "web-app", "select 'it is served'"); got != "it is served" {
		t.Error(got)
	}

	a.follow(t, "update_database", on(map[string]any{"shape": "highly-available"}))
	a.follow(t, "update_database", on(map[string]any{"storage": "2Gi"}))
	if db, text := a.do(t, "describe_database", on(nil)); db["shape"] != "highly-available" || db["storage"] != "2Gi" || fmt.Sprint(db["readyInstances"]) != "2" {
		t.Error(text)
	}

	a.do(t, "rotate_credential", on(map[string]any{"credential": "web-app"}))
	within(t, 2*time.Minute, "a new password", func() string {
		if password() == was {
			return "it is the old one"
		}
		return ready()
	})
	if got := j.connects(t, "after", "web-app", "select 'it is served'"); got != "it is served" {
		t.Error(got)
	}

	a.do(t, "create_backup", on(map[string]any{"name": "by-hand"}))
	within(t, 5*time.Minute, "the backup", func() string {
		_, text, err := a.try(t.Context(), "list_backups", on(nil))
		if err != nil {
			return err.Error()
		}
		if !strings.Contains(text, `"phase":"Ready"`) {
			return text
		}
		return ""
	})
	if _, text := a.do(t, "run_sql", on(map[string]any{"statement": "select count(*) from orders"})); !strings.Contains(text, `[["2"]]`) {
		t.Error(text)
	}
}
