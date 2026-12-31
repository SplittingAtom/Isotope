//go:build chart

package chart

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/splittingatom/isotope/internal/identity/catalysttest"
)

// evidence is every secret there was, and everything that anybody could read. It is gathered while
// the journeys run, because passwords are replaced and pods go away with their logs.
type evidence struct {
	mu sync.Mutex
	// secrets are what each is, by its value.
	secrets map[string]string
	// said is what came out of the installation, by where.
	said map[string]*bytes.Buffer
}

func (e *evidence) secret(what, value string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(value) >= 8 && e.secrets[value] == "" {
		e.secrets[value] = what
	}
}

func (e *evidence) say(where, text string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.said[where] == nil {
		e.said[where] = &bytes.Buffer{}
	}
	e.said[where].WriteString(text + "\n")
}

// leaks are the secrets that were said, as they are or in one of the ways that text is written.
func (e *evidence) leaks() (found []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for value, what := range e.secrets {
		quoted, _ := json.Marshal(value)
		for _, form := range slices.Compact([]string{value, strings.Trim(string(quoted), `"`), url.QueryEscape(value), base64.StdEncoding.EncodeToString([]byte(value))}) {
			for where, text := range e.said {
				if at := bytes.Index(text.Bytes(), []byte(form)); at >= 0 {
					around := text.Bytes()[max(0, at-200):at]
					found = append(found, fmt.Sprintf("%s is in %s, after: %s", what, where, around))
				}
			}
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// once are the answers that have a secret because somebody asked for one. It is shown to them, once.
//
//nolint:gochecknoglobals // It is a table.
var once = regexp.MustCompile(`^POST /api/v1/(tokens|projects/[^/]+/databases/[^/]+/personal-credentials)$`)

// listen notes every answer of the API and the MCP server, and what tools were given.
func (e *evidence) listen(answer *http.Response) error {
	r := answer.Request
	text, err := io.ReadAll(answer.Body)
	if err != nil {
		return err
	}
	answer.Body = io.NopCloser(bytes.NewReader(text))
	path, what := r.URL.Path, r.Method+" "+r.URL.Path
	switch {
	case once.MatchString(what) && answer.StatusCode == http.StatusCreated:
		var given struct{ Secret, Password string }
		if json.Unmarshal(text, &given) == nil {
			e.secret("what "+what+" gave", given.Secret)
			e.secret("what "+what+" gave", given.Password)
		}
	case strings.HasPrefix(path, "/api/"), path == "/mcp":
		e.say("the answers of "+what, string(text))
	}
	if path == "/api/auth/callback" {
		for _, cookie := range answer.Cookies() {
			e.secret("the cookie "+cookie.Name, cookie.Value)
		}
	}
	return nil
}

// watch learns the passwords and keys in the cluster as they come, those that are replaced too.
func (j *journeys) watch(t *testing.T) {
	t.Helper()
	look := func() {
		out, err := j.run(t, "", "kubectl", "get", "secrets", "-A", "-o", "json")
		if err != nil {
			return
		}
		var all struct {
			Items []struct {
				Type     string
				Metadata struct{ Namespace, Name string }
				Data     map[string][]byte
			}
		}
		if json.Unmarshal([]byte(out), &all) != nil {
			return
		}
		for _, s := range all.Items {
			if s.Metadata.Namespace == "kube-system" || strings.HasPrefix(s.Type, "helm.sh/") {
				continue
			}
			for name, value := range s.Data {
				text := string(value)
				switch {
				case strings.HasSuffix(name, ".key"):
					if lines := strings.Split(text, "\n"); len(lines) > 3 {
						text = lines[2] // One line of a key is enough to know it by, and the first are alike.
					}
				case name != "password" && name != "SECRET_ACCESS_KEY" && name != "directory-key" && name != "ACCESS_SECRET_KEY":
					continue
				}
				j.evidence.secret(name+" of "+s.Metadata.Namespace+"/"+s.Metadata.Name, text)
			}
		}
	}
	look()
	go func() {
		for t.Context().Err() == nil {
			time.Sleep(2 * time.Second)
			look()
		}
	}()
}

// collect reads what a person with access to the cluster could read now.
func (j *journeys) collect(t *testing.T) {
	t.Helper()
	pods := j.kubectl(t, "", "get", "pods", "-A", "-o", `jsonpath={range .items[*]}{.metadata.namespace}/{.metadata.name}/{.status.podIP}/{.status.phase}/{.metadata.labels.cnpg\.io/podRole}/{.metadata.labels.app\.kubernetes\.io/name}{"\n"}{end}`)
	var all sync.WaitGroup
	places := make(chan struct{}, 6)
	for _, pod := range strings.Split(pods, "\n") {
		p := strings.Split(pod, "/")
		if len(p) != 6 || p[0] == "kube-system" || p[0] == "local-path-storage" {
			continue
		}
		all.Go(func() {
			places <- struct{}{}
			defer func() { <-places }()
			for _, more := range [][]string{nil, {"--previous"}} {
				if text, err := j.run(t, "", "kubectl", append([]string{"-n", p[0], "logs", p[1], "--all-containers", "--tail=-1"}, more...)...); err == nil {
					j.evidence.say("the log of "+p[0]+"/"+p[1], text)
				}
			}
			port := ""
			switch {
			case p[4] == "instance":
				port = "9187"
			case p[4] == "pooler":
				port = "9127"
			case p[5] == "isotope-controller":
				port = "8081"
			}
			if port == "" || p[3] != "Running" {
				return
			}
			if text, err := j.metrics(t, p[0], p[1], port); err == nil && strings.Contains(text, "# TYPE") {
				j.evidence.say("the metrics of "+p[0]+"/"+p[1], text)
			}
		})
	}
	all.Wait()
	// Everything but Secrets: events, what Isotope and the operator keep, and what pods are given.
	kinds := j.kubectl(t, "", "api-resources", "--verbs=list", "-o", "name")
	for _, kind := range strings.Fields(kinds) {
		own := strings.HasSuffix(kind, "isotope.splittingatom.io") || strings.HasSuffix(kind, "cnpg.io")
		if own || slices.Contains([]string{"events", "configmaps", "pods", "deployments.apps", "jobs.batch"}, kind) {
			j.evidence.say("the "+kind, j.kubectl(t, "", "get", kind, "-A", "-o", "json"))
		}
	}
}

// metrics reads them from inside the pod, as nobody else than Prometheus gets to those of a database.
func (j *journeys) metrics(t *testing.T, namespace, pod, port string) (string, error) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	forward := exec.CommandContext(ctx, "kubectl", "-n", namespace, "port-forward", "pod/"+pod, ":"+port)
	forward.Env = append(os.Environ(), "KUBECONFIG="+j.kubeconfig)
	out, err := forward.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := forward.Start(); err != nil {
		return "", err
	}
	defer func() { cancel(); _ = forward.Wait() }()
	line, err := bufio.NewReader(out).ReadString('\n')
	address, _, found := strings.Cut(strings.TrimPrefix(line, "Forwarding from "), " -> ")
	if err != nil || !found {
		return "", fmt.Errorf("no way to %s: %q, %w", pod, line, err)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/metrics", nil)
	if err != nil {
		return "", err
	}
	answer, err := http.DefaultClient.Do(r)
	if err != nil {
		return "", err
	}
	defer func() { _ = answer.Body.Close() }()
	text, err := io.ReadAll(answer.Body)
	return string(text), err
}

// noSecrets is ac-7. It comes after the other journeys, and looks at all of what they did.
func (j *journeys) noSecrets(t *testing.T) {
	j.serve(t) // The ways in that the journey before opened went with it.
	// What else has to do with secrets: a personal credential, a password in a statement, and
	// credentials that are wrong.
	const mine = "/projects/shop/databases/orders"
	want := func(credential, method, path, body string, status int) map[string]any {
		t.Helper()
		got, fields, text := j.ask(t, credential, method, path, body)
		if got != status {
			t.Fatalf("%s %s: %d %s", method, path, got, text)
		}
		return fields
	}
	wrong := "wrong-" + rand.Text()
	j.evidence.secret("a credential that is wrong", wrong)
	want(wrong, "GET", "/databases", "", http.StatusUnauthorized)
	if status, _, text := j.ask(t, key, "POST", "/object-stores", fmt.Sprintf(`{"name":"other","endpointURL":%q,"bucket":"backups","region":"us-east-1","keys":{"accessKeyId":%q,"secretAccessKey":%q}}`, j.storeAddress(t), j.id, wrong)); status == http.StatusCreated {
		t.Errorf("a store with a wrong key was registered: %s", text)
	}
	typed := "Typed" + rand.Text()
	j.evidence.secret("a password in a statement", typed)
	for _, statement := range []string{"create role somebody password '" + typed + "'", "alter role somebody passwrd 'x' password '" + typed + "'", "create role somebody password '" + typed} {
		status, _, _ := j.ask(t, "key-member", "POST", mine+"/sql", fmt.Sprintf(`{"statement":%q,"allowChanges":true}`, statement))
		if status == http.StatusOK {
			t.Errorf("it ran: %s", statement)
		}
	}
	within(t, 2*time.Minute, "access from outside", func() string {
		if status, _, text := j.ask(t, "key-member", "PATCH", mine, `{"exposure":{"external":true,"allowedAddresses":["203.0.113.7/32"]}}`); status != http.StatusOK {
			return text
		}
		return ""
	})
	within(t, 2*time.Minute, "a personal credential", func() string {
		status, fields, text := j.ask(t, "key-member", "POST", mine+"/personal-credentials", `{"access":"read-only","hours":1}`)
		if status != http.StatusCreated {
			return fmt.Sprintf("%d %s", status, text)
		}
		if password, _ := fields["password"].(string); password == "" {
			t.Errorf("there is no password in the answer's %v", slices.Sorted(maps.Keys(fields)))
		}
		return ""
	})
	for _, path := range []string{"/audit?limit=200", "/projects/shop/audit?limit=200", "/projects/shop/operations?limit=200", "/projects/shop/statements?limit=200", mine + "/logs?limit=1000", mine + "/top-queries?limit=100", mine + "/credentials", mine, "/object-stores", "/settings"} {
		want(key, "GET", path, "", http.StatusOK)
	}
	j.catalyst.Set(func(c *catalysttest.Catalyst) {
		for credential, of := range c.Credentials {
			j.evidence.secret("a "+of.TokenType+" of "+of.PersonID, credential)
		}
	})
	time.Sleep(3 * time.Second) // What was made last is known by now, too.
	j.collect(t)

	e := j.evidence
	var size int
	var places []string
	for where, text := range e.said {
		size += text.Len()
		places = append(places, where)
	}
	slices.Sort(places)
	t.Logf("%d secrets, looked for in %d MB from %d places", len(e.secrets), size>>20, len(places))
	for what, least := range map[string]int{"the log of isotope-system/": 8, "the metrics of ": 3, "the events": 1, "the answers of POST /mcp": 1, "the answers of GET /api/v1/audit": 1, "the databases.isotope": 1} {
		if n := len(slices.DeleteFunc(slices.Clone(places), func(p string) bool { return !strings.HasPrefix(p, what) })); n < least {
			t.Errorf("there are %d places like %q: %v", n, what, places)
		}
	}
	for _, what := range []string{"password of web/web-app", "directory-key of isotope-system/catalyst", "what POST /api/v1/tokens gave", "what POST /api/v1/projects/shop/databases/orders/personal-credentials gave"} {
		if !slices.Contains(slices.Collect(maps.Values(e.secrets)), what) {
			t.Errorf("%s was not looked for", what)
		}
	}
	if e.secrets[j.site.secret] == "" {
		t.Error("the key of the object store was not looked for")
	}
	for _, leak := range e.leaks() {
		t.Error(leak)
	}

	// A password in a log line would have been found.
	password := j.kubectl(t, "", "-n", "web", "get", "secret", "web-app", "-o", "go-template={{.data.password | base64decode}}")
	planted := &journeys{site: j.site, evidence: &evidence{secrets: map[string]string{password: "the planted password"}, said: map[string]*bytes.Buffer{}}}
	image := j.kubectl(t, "", "-n", "iso-shop", "get", "pods", "-l", "cnpg.io/podRole=instance", "-o", `jsonpath={.items[0].spec.containers[?(@.name=="postgres")].image}`)
	j.kubectl(t, "", "-n", "iso-store", "run", "talks", "--restart=Never", "--image="+image, "--env=IT="+base64.StdEncoding.EncodeToString([]byte("x"+password)), "--command", "--", "sh", "-c", `echo "connecting with $(echo $IT | base64 -d | cut -c2-)"`)
	within(t, time.Minute, "the pod that talks", func() string {
		if phase := j.kubectl(t, "", "-n", "iso-store", "get", "pod", "talks", "-o", "jsonpath={.status.phase}"); phase != "Succeeded" {
			return phase
		}
		return ""
	})
	planted.collect(t)
	if found := planted.evidence.leaks(); len(found) != 1 || !strings.Contains(found[0], "the planted password is in the log of iso-store/talks") {
		t.Errorf("of a password in a log, this was found: %v", found)
	}
}
