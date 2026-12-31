//go:build chart

// Package chart installs Isotope as its users do, and uses it through its API alone. Run it
// with: make test-chart
package chart

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"

	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/identity/catalysttest"
)

const (
	system = "isotope-system"
	key    = "key-admin"
)

// site is a cluster with the tools to work on it.
type site struct {
	kubeconfig string
	catalyst   *catalysttest.Catalyst
	prometheus string
	api        string
	// Keys of the object store.
	id, secret string
}

func (s *site) run(t *testing.T, stdin, name string, args ...string) (string, error) {
	t.Helper()
	command := exec.CommandContext(t.Context(), name, args...)
	command.Env = append(os.Environ(), "KUBECONFIG="+s.kubeconfig)
	command.Stdin = strings.NewReader(stdin)
	out, err := command.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (s *site) kubectl(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	out, err := s.run(t, stdin, "kubectl", args...)
	if err != nil {
		t.Fatalf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// helm installs or upgrades the chart.
func (s *site) helm(t *testing.T, tag string, settings ...string) (string, error) {
	t.Helper()
	args := []string{"upgrade", "--install", "isotope", "../../charts/isotope", "-n", system, "--create-namespace", "--wait", "--timeout", "10m",
		"--set", "image.registry=example.com/chart-test,image.tag=" + tag + ",image.pullPolicy=Never,history.storage=1Gi",
		"--set", "publicURL=" + s.catalyst.Resource + ",catalyst.url=" + s.catalyst.URL + ",catalyst.consoleClientID=" + catalysttest.ConsoleClientID + ",catalyst.directoryKeySecret.name=catalyst,monitoring.prometheusURL=" + s.prometheus}
	for _, setting := range settings {
		args = append(args, "--set", setting)
	}
	return s.run(t, "", "../../bin/helm", args...)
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
		time.Sleep(time.Second)
	}
}

func open(t *testing.T, name string) *site {
	t.Helper()
	s := &site{kubeconfig: "../../bin/" + name + ".kubeconfig", catalyst: catalysttest.NewAt(t, os.Getenv("CHART_HOST")), id: "chart" + rand.Text()[:12], secret: rand.Text()}
	s.catalyst.Set(func(c *catalysttest.Catalyst) {
		c.People["admin"] = &catalysttest.Person{ID: "admin", Name: "Person admin", Email: "admin@example.com", Groups: []string{identity.AdministratorsGroup}}
		c.Credentials[key] = catalysttest.Credential{TokenType: "personal_key", PersonID: "admin"}
	})
	// It has no metrics. The end-to-end tests have a real one.
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort(os.Getenv("CHART_HOST"), "0"))
	if err != nil {
		t.Fatal(err)
	}
	prometheus := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	_ = prometheus.Listener.Close()
	prometheus.Listener = listener
	prometheus.Start()
	t.Cleanup(prometheus.Close)
	s.prometheus = prometheus.URL
	s.kubectl(t, "", "create", "namespace", system)
	s.kubectl(t, "", "-n", system, "create", "secret", "generic", "catalyst", "--from-literal=directory-key="+catalysttest.DirectoryKey)
	s.kubectl(t, "", "create", "namespace", "iso-store")
	s.kubectl(t, "", "-n", "iso-store", "create", "secret", "generic", "object-store", "--from-literal=ACCESS_KEY_ID="+s.id, "--from-literal=SECRET_ACCESS_KEY="+s.secret)
	s.kubectl(t, "", "apply", "-f", "../e2e/rustfs.yaml")
	return s
}

// ready gives the cluster what Isotope needs and kind does not bring. Its storage is a directory,
// whose size nobody enforces.
func (s *site) ready(t *testing.T) {
	t.Helper()
	s.kubectl(t, "", "patch", "storageclass", "standard", "-p", `{"allowVolumeExpansion":true}`)
	s.kubectl(t, `{"apiVersion":"networking.k8s.io/v1","kind":"IngressClass","metadata":{"name":"test"},"spec":{"controller":"example.com/test"}}`, "apply", "-f", "-")
}

// ask sends a request to the API, as the administrator unless the credential is another.
func (s *site) ask(t *testing.T, credential, method, path, body string) (int, map[string]any, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, s.api+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+credential)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, nil, err.Error()
	}
	defer func() { _ = response.Body.Close() }()
	text, _ := io.ReadAll(response.Body)
	var fields map[string]any
	_ = json.Unmarshal(text, &fields)
	return response.StatusCode, fields, string(text)
}

// forward opens a way to the API, as an ingress would.
func (s *site) forward(t *testing.T) {
	t.Helper()
	s.api = s.open(t, "isotope-api") + "/api/v1"
	within(t, 30*time.Second, "the API", func() string {
		if status, _, text := s.ask(t, "nobody", "GET", "/me", ""); status != http.StatusUnauthorized {
			return fmt.Sprintf("%d %s", status, text)
		}
		return ""
	})
}

// open forwards a port of this machine to a service, and returns its address.
func (s *site) open(t *testing.T, service string) string {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	command := exec.CommandContext(t.Context(), "kubectl", "-n", system, "port-forward", "service/"+service, strings.Split(address, ":")[1]+":80")
	command.Env = append(os.Environ(), "KUBECONFIG="+s.kubeconfig)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	return "http://" + address
}

// withKey sends the administrator's key with every request.
type withKey struct{}

func (withKey) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+key)
	return http.DefaultTransport.RoundTrip(r)
}

func (s *site) storeAddress(t *testing.T) string {
	t.Helper()
	return "http://" + s.kubectl(t, "", "get", "nodes", "-o", `jsonpath={.items[0].status.addresses[?(@.type=="InternalIP")].address}`) + ":30900"
}

// store registers the object store of this cluster.
func (s *site) store(t *testing.T) {
	t.Helper()
	// The admission check, the API and the history database all take part in each of these.
	store := fmt.Sprintf(`{"name":"main","endpointURL":%q,"bucket":"backups","region":"us-east-1","keys":{"accessKeyID":%q,"secretAccessKey":%q}}`, s.storeAddress(t), s.id, s.secret)
	within(t, 3*time.Minute, "the object store", func() string {
		if status, _, text := s.ask(t, key, "POST", "/object-stores", store); status != http.StatusCreated {
			return fmt.Sprintf("%d %s", status, text)
		}
		return ""
	})
}

// use does what a new installation is for: it registers a store and runs a database.
func (s *site) use(t *testing.T, shape string) {
	t.Helper()
	s.forward(t)
	s.store(t)
	within(t, time.Minute, "a project", func() string {
		if status, _, text := s.ask(t, key, "POST", "/projects", `{"name":"apps","objectStore":"main"}`); status != http.StatusCreated {
			return fmt.Sprintf("%d %s", status, text)
		}
		return ""
	})
	within(t, time.Minute, "a database to be accepted", func() string {
		if status, _, text := s.ask(t, key, "POST", "/projects/apps/databases", `{"name":"notes","preset":"small","storage":"1Gi","shape":"`+shape+`","postgres":{"version":"18"}}`); status != http.StatusCreated {
			return fmt.Sprintf("%d %s", status, text)
		}
		return ""
	})
	within(t, 8*time.Minute, "the database", func() string {
		_, fields, text := s.ask(t, key, "GET", "/projects/apps/databases/notes", "")
		if status, _ := fields["status"].(map[string]any); status["phase"] != "Ready" {
			return text
		}
		return ""
	})
	within(t, time.Minute, "a backup to be accepted", func() string {
		if status, _, text := s.ask(t, key, "POST", "/projects/apps/backups", `{"name":"kept","database":"notes"}`); status != http.StatusCreated {
			return fmt.Sprintf("%d %s", status, text)
		}
		return ""
	})
	within(t, 5*time.Minute, "the backup", func() string {
		_, fields, text := s.ask(t, key, "GET", "/projects/apps/backups/kept", "")
		if status, _ := fields["status"].(map[string]any); status["phase"] != "Ready" {
			return text
		}
		return ""
	})
	// Finished operations are kept in the history database, by the controller.
	within(t, 2*time.Minute, "the operation in the history", func() string {
		if status, _, text := s.ask(t, key, "GET", "/projects/apps/operations", ""); status != http.StatusOK || !strings.Contains(text, `"create"`) {
			return fmt.Sprintf("%d %s", status, text)
		}
		return ""
	})
}

func (s *site) pods(t *testing.T, namespace string) []corev1.Pod {
	t.Helper()
	var pods corev1.PodList
	if err := json.Unmarshal([]byte(s.kubectl(t, "", "-n", namespace, "get", "pods", "-o", "json")), &pods); err != nil {
		t.Fatal(err)
	}
	return pods.Items
}

// restart restarts the parts that answer requests while clients ask without a pause, each time on a
// new connection, by the way that an ingress outside the cluster takes.
func (s *site) restart(t *testing.T) {
	t.Helper()
	want := map[string]int{"isotope-api": http.StatusUnauthorized, "isotope-mcp": http.StatusUnauthorized, "isotope-console": http.StatusOK}
	path := map[string]string{"isotope-api": "/api/v1/me", "isotope-mcp": "/mcp", "isotope-console": "/"}
	node := s.kubectl(t, "", "get", "nodes", "-o", `jsonpath={.items[0].status.addresses[?(@.type=="InternalIP")].address}`)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	get := func(url string) (int, error) {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		if err != nil {
			return 0, err
		}
		response, err := client.Do(request)
		if err != nil {
			return 0, err
		}
		return response.StatusCode, response.Body.Close()
	}

	stop := make(chan struct{})
	var clients sync.WaitGroup
	var asked, failed atomic.Int64
	restart := []string{"-n", system, "rollout", "restart"}
	for name, status := range want {
		s.kubectl(t, "", "-n", system, "expose", "deployment", name, "--name=test-"+name, "--type=NodePort", "--port=80", "--target-port=http")
		url := "http://" + net.JoinHostPort(node, s.kubectl(t, "", "-n", system, "get", "service", "test-"+name, "-o", "jsonpath={.spec.ports[0].nodePort}")) + path[name]
		within(t, 30*time.Second, url, func() string {
			if got, err := get(url); err != nil || got != status {
				return fmt.Sprint(got, err)
			}
			return ""
		})
		for range 4 {
			clients.Go(func() {
				for {
					select {
					case <-stop:
						return
					case <-time.After(5 * time.Millisecond):
					}
					asked.Add(1)
					if got, err := get(url); err != nil || got != status {
						if failed.Add(1) <= 5 {
							t.Errorf("%s answered %d, %v", name, got, err)
						}
					}
				}
			})
		}
		restart = append(restart, "deployment/"+name)
	}
	defer func() {
		close(stop)
		clients.Wait()
		t.Logf("%d of %d requests failed", failed.Load(), asked.Load())
		for name := range want {
			s.kubectl(t, "", "-n", system, "delete", "service", "test-"+name)
		}
	}()
	s.kubectl(t, "", restart...)
	for name := range want {
		s.kubectl(t, "", "-n", system, "rollout", "status", "deployment/"+name, "--timeout=180s")
	}
	time.Sleep(10 * time.Second) // Until the last old one is gone.
}

func TestInstall(t *testing.T) {
	s := open(t, "isotope-chart-empty")

	made := func(t *testing.T) {
		t.Helper()
		if out := s.kubectl(t, "", "get", "deployments,services,roles,clusterroles,crds", "-A", "-o", "name"); strings.Contains(out, "isotope") || strings.Contains(out, "cnpg") {
			t.Errorf("something was made: %s", out)
		}
	}
	t.Run("what the cluster and the settings lack is named, all at once", func(t *testing.T) {
		out, err := s.helm(t, "one", "publicURL=http://isotope.example.com", "monitoring.enabled=true", "monitoring.prometheusURL=", "external.domain=db.example.com", "external.namespace=edge", "catalyst.directoryKeySecret.name=other")
		for _, want := range []string{"the default storage class, standard, does not let a volume grow", "no ingress controller", "monitoring.prometheusURL is needed", "publicURL has to begin with https://", "the resource types of the Prometheus Operator",
			`no namespace "monitoring"`, "needs Traefik", `no namespace "edge"`, `no Secret "other"`} {
			if err == nil || !strings.Contains(out, want) {
				t.Errorf("it does not say %q: %v, %s", want, err, out)
			}
		}
		made(t)
	})
	s.ready(t)
	t.Run("an ingress that would not work is refused", func(t *testing.T) {
		s.kubectl(t, "", "-n", system, "create", "secret", "generic", "opaque")
		for want, settings := range map[string][]string{
			"Set ingress.className to one of: test": {"ingress.tlsSecret=none"},
			`no ingress class "other"`:              {"ingress.tlsSecret=none", "ingress.className=other"},
			`no Secret "none"`:                      {"ingress.tlsSecret=none", "ingress.className=test"},
			"needs the type kubernetes.io/tls":      {"ingress.tlsSecret=opaque", "ingress.className=test"},
			`no storage class "fast"`:               {"history.storageClass=fast"},
		} {
			if out, err := s.helm(t, "one", append(settings, "ingress.enabled="+fmt.Sprint(settings[0] != "history.storageClass=fast"))...); err == nil || !strings.Contains(out, want) {
				t.Errorf("it does not say %q: %v, %s", want, err, out)
			}
		}
		made(t)
	})
	t.Run("a Catalyst or a Prometheus that would not do is named", func(t *testing.T) {
		s.catalyst.Set(func(c *catalysttest.Catalyst) { c.Version = "2" })
		out, err := s.helm(t, "one", "monitoring.prometheusURL="+s.catalyst.URL)
		s.catalyst.Set(func(c *catalysttest.Catalyst) { c.Version = "1" })
		for _, want := range []string{`its introspection contract is at version 2, and Isotope needs version 1`, "Prometheus at " + s.catalyst.URL} {
			if err == nil || !strings.Contains(out, want) {
				t.Errorf("it does not say %q: %v, %s", want, err, out)
			}
		}
		made(t)
		// Helm calls this second attempt an upgrade.
		if out, err := s.helm(t, "one", "catalyst.url=http://nowhere.example.com"); err == nil || !strings.Contains(out, "Catalyst at http://nowhere.example.com") {
			t.Errorf("got %v, %s", err, out)
		}
		made(t)
	})
	t.Run("an unsupported CloudNativePG is refused", func(t *testing.T) {
		s.kubectl(t, "", "create", "namespace", "old")
		s.kubectl(t, `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"namespace":"old","name":"cnpg","labels":{"app.kubernetes.io/name":"cloudnative-pg"}},"spec":{"replicas":0,"selector":{"matchLabels":{"a":"b"}},
			"template":{"metadata":{"labels":{"a":"b"}},"spec":{"containers":[{"name":"manager","image":"example.com/cloudnative-pg/cloudnative-pg:1.28.1"}]}}}}`, "apply", "-f", "-")
		for _, enabled := range []string{"true", "false"} {
			if out, err := s.helm(t, "one", "cloudnative-pg.enabled="+enabled); err == nil || !strings.Contains(out, "CloudNativePG 1.28.1 is installed in the namespace old; Isotope supports 1.31") {
				t.Errorf("got %v, %s", err, out)
			}
		}
		s.kubectl(t, "", "delete", "namespace", "old")
	})
	t.Run("without any, it cannot be left out", func(t *testing.T) {
		if out, err := s.helm(t, "one", "cloudnative-pg.enabled=false"); err == nil || !strings.Contains(out, "CloudNativePG is not installed") {
			t.Errorf("got %v, %s", err, out)
		}
		if out := s.kubectl(t, "", "-n", system, "get", "deployments", "-o", "name"); out != "" {
			t.Errorf("something was made: %s", out)
		}
	})

	// Earlier versions of the operator and the plugin, for the upgrade below.
	began := time.Now()
	if out, err := s.helm(t, "one", "cloudnative-pg.image.tag="+os.Getenv("CHART_OPERATOR_BEFORE"), "plugin-barman-cloud.image.tag="+os.Getenv("CHART_PLUGIN_BEFORE"), "plugin-barman-cloud.sidecarImage.tag="+os.Getenv("CHART_PLUGIN_BEFORE")); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, s.kubectl(t, "", "get", "pods", "-A"))
	}
	t.Logf("installed in %s", time.Since(began).Round(time.Second))
	s.use(t, "highly-available")

	t.Run("the console is served, and its other addresses are its own", func(t *testing.T) {
		const inCluster = "/api/v1/namespaces/" + system + "/services/isotope-console:http/proxy"
		for _, path := range []string{"/", "/projects/apps"} {
			if page := s.kubectl(t, "", "get", "--raw", inCluster+path); !strings.Contains(page, `<div id="root">`) {
				t.Errorf("%s is %.300s", path, page)
			}
		}
	})
	t.Run("an agent finds the database", func(t *testing.T) {
		at := s.open(t, "isotope-mcp") + "/mcp"
		within(t, 30*time.Second, "the MCP server", func() string {
			session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: at, HTTPClient: &http.Client{Transport: withKey{}}, DisableStandaloneSSE: true}, nil)
			if err != nil {
				return err.Error()
			}
			defer func() { _ = session.Close() }()
			r, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_databases"})
			if err != nil {
				return err.Error()
			}
			if text, _ := json.Marshal(r.StructuredContent); r.IsError || !strings.Contains(string(text), `"name":"notes"`) {
				t.Errorf("got %s", text)
			}
			return ""
		})
	})
	t.Run("a restart fails no request", func(t *testing.T) { s.restart(t) })
	t.Run("nothing runs as root or writes to its image", func(t *testing.T) {
		replicas := map[string]int{}
		for _, pod := range append(s.pods(t, system), s.pods(t, "iso-apps")...) {
			replicas[pod.Labels["app.kubernetes.io/name"]]++
			replicas[pod.Labels["cnpg.io/cluster"]+pod.Labels["cnpg.io/podRole"]]++
			for _, container := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
				context, whole := container.SecurityContext, pod.Spec.SecurityContext
				if context == nil || context.ReadOnlyRootFilesystem == nil || !*context.ReadOnlyRootFilesystem {
					t.Errorf("%s/%s, container %s: its root filesystem is writable", pod.Namespace, pod.Name, container.Name)
				}
				if own := context != nil && context.RunAsNonRoot != nil && *context.RunAsNonRoot; !own && (whole == nil || whole.RunAsNonRoot == nil || !*whole.RunAsNonRoot) {
					t.Errorf("%s/%s, container %s: it may run as root", pod.Namespace, pod.Name, container.Name)
				}
			}
		}
		for _, name := range []string{"isotope-controller", "isotope-api", "isotope-mcp", "isotope-console", "isotope-historyinstance"} {
			if replicas[name] != 2 {
				t.Errorf("%s has %d replicas, want 2", name, replicas[name])
			}
		}
	})

	t.Run("Helm knows no password", func(t *testing.T) {
		values, err := s.run(t, "", "../../bin/helm", "-n", system, "get", "all", "isotope")
		if err != nil {
			t.Fatal(err)
		}
		password := s.kubectl(t, "", "-n", system, "get", "secret", "isotope-history-app", "-o", `go-template={{.data.password | base64decode}}`)
		for what, secret := range map[string]string{"the history database's password": password, "the directory key": catalysttest.DirectoryKey, "the store's key": s.secret} {
			if secret == "" || strings.Contains(values, secret) {
				t.Errorf("%s is in Helm's record, or empty", what)
			}
		}
	})

	t.Run("an upgrade does not restart databases", func(t *testing.T) {
		look := func(t *testing.T) string {
			t.Helper()
			var all []string
			for _, pod := range s.pods(t, "iso-apps") {
				if pod.Status.Phase == corev1.PodSucceeded {
					continue
				}
				var restarts int32
				for _, status := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
					restarts += status.RestartCount
				}
				line := fmt.Sprintf("%s %s, %d restarts", pod.Name, pod.UID, restarts)
				if pod.Labels["cnpg.io/podRole"] == "instance" {
					line += ", since " + s.kubectl(t, "", "-n", "iso-apps", "exec", pod.Name, "-c", "postgres", "--", "psql", "-qAt", "-c", "select pg_postmaster_start_time(), pg_is_in_recovery()")
				}
				all = append(all, line)
			}
			slices.Sort(all)
			return strings.Join(all, "\n")
		}
		before := look(t)
		certificates := func() string {
			return s.kubectl(t, "", "-n", system, "get", "secrets", "isotope-admission-tls", "barman-cloud-server-tls", "barman-cloud-client-tls", "-o", "jsonpath={.items[*].data}")
		}
		had := certificates()
		if out, err := s.helm(t, "two"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if out := s.kubectl(t, "", "-n", system, "get", "deployments", "-o", "jsonpath={..image}"); strings.Contains(out, ":one") || !regexp.MustCompile(`cloudnative-pg:1\.31\.0`).MatchString(out) {
			t.Errorf("it runs %s", out)
		}
		time.Sleep(2 * time.Minute) // Time for the operator to do what it should not.
		if after := look(t); after != before {
			t.Errorf("before:\n%s\nafter:\n%s", before, after)
		}
		sidecars := func(t *testing.T) string {
			t.Helper()
			var all []string
			for _, pod := range s.pods(t, "iso-apps") {
				for _, container := range pod.Spec.InitContainers {
					if strings.Contains(container.Image, "sidecar") {
						all = append(all, regexp.MustCompile(`[^:]*$`).FindString(container.Image))
					}
				}
			}
			return strings.Join(all, " ")
		}
		was := os.Getenv("CHART_PLUGIN_BEFORE")
		if now := sidecars(t); now != was+" "+was {
			t.Errorf("outside the maintenance window the plugin's containers are %s", now)
		}
		if certificates() != had {
			t.Error("the certificates were replaced")
		}
		s.forward(t)
		within(t, 2*time.Minute, "a change after the upgrade", func() string {
			if status, _, text := s.ask(t, key, "PATCH", "/projects/apps/databases/notes", `{"backup":{"retentionDays":8}}`); status != http.StatusOK {
				return fmt.Sprintf("%d %s", status, text)
			}
			return ""
		})
		// A window that is open now, and past the first half hour over which databases begin.
		opened := time.Now().UTC().Add(-40 * time.Minute)
		window := fmt.Sprintf(`{"maintenanceWindow":{"day":%q,"startUTC":%q}}`, strings.ToLower(opened.Weekday().String()), opened.Format("15:04"))
		within(t, 2*time.Minute, "the window", func() string {
			if status, _, text := s.ask(t, key, "PATCH", "/projects/apps/databases/notes", window); status != http.StatusOK {
				return fmt.Sprintf("%d %s", status, text)
			}
			return ""
		})
		within(t, 8*time.Minute, "the plugin's new version, in the window", func() string {
			if now := sidecars(t); strings.Contains(now, was) || strings.Count(now, "v") != 2 {
				return now
			}
			if _, fields, text := s.ask(t, key, "GET", "/projects/apps/databases/notes", ""); fields["status"].(map[string]any)["phase"] != "Ready" {
				return text
			}
			return ""
		})
	})

	t.Run("uninstalling leaves the databases", func(t *testing.T) {
		if out, err := s.run(t, "", "../../bin/helm", "-n", system, "uninstall", "isotope", "--wait"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if out := s.kubectl(t, "", "-n", "iso-apps", "exec", "-i", "notes-1", "-c", "postgres", "--", "psql", "-qAt", "-c", "select 'served'"); !strings.Contains(out, "served") {
			t.Error(out)
		}
		s.kubectl(t, "", "-n", "iso-apps", "get", "databases.isotope.splittingatom.io", "notes")
		s.kubectl(t, "", "-n", system, "get", "clusters.postgresql.cnpg.io", "isotope-history")
	})
}

func TestExisting(t *testing.T) {
	s := open(t, "isotope-chart-existing")
	s.ready(t)
	manifest, err := (&http.Client{Timeout: time.Minute}).Get("https://github.com/cloudnative-pg/cloudnative-pg/releases/download/v1.31.0/cnpg-1.31.0.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manifest.Body.Close() }()
	var text bytes.Buffer
	if _, err := io.Copy(&text, manifest.Body); err != nil || manifest.StatusCode != http.StatusOK {
		t.Fatal(manifest.Status, err)
	}
	s.kubectl(t, text.String(), "apply", "--server-side", "-f", "-")
	s.kubectl(t, "", "-n", "cnpg-system", "rollout", "status", "deployment/cnpg-controller-manager", "--timeout=180s")

	if out, err := s.helm(t, "one"); err == nil || !strings.Contains(out, "To use it, set cloudnative-pg.enabled to false") {
		t.Errorf("got %v, %s", err, out)
	}
	if out, err := s.helm(t, "one", "cloudnative-pg.enabled=false"); err == nil || !strings.Contains(out, "Set plugin-barman-cloud.namespaceOverride to cnpg-system") {
		t.Errorf("got %v, %s", err, out)
	}
	if out, err := s.helm(t, "one", "cloudnative-pg.enabled=false", "plugin-barman-cloud.namespaceOverride=cnpg-system"); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, s.kubectl(t, "", "get", "pods", "-A"))
	}
	s.use(t, "single")
	operators := s.kubectl(t, "", "get", "deployments", "-A", "-l", "app.kubernetes.io/name=cloudnative-pg", "-o", "jsonpath={.items[*].metadata.namespace}")
	if operators != "cnpg-system" {
		t.Errorf("there are operators in %s", operators)
	}
}
