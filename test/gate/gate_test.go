//go:build gate

// Package gate does each step of the P1 gate (ISO-27) through the API of an installation, wherever
// that is. hack/gate.sh runs it.
package gate

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	project = "gate"
	// app is the application, its credential and the Secret with that.
	app = "app"
	// target is how long a client may be unable to write during a planned change.
	target = 10 * time.Second
)

// apps is a namespace of an application: it exists, and is not Isotope's.
var apps = os.Getenv("GATE_APPS")

func ask(t *testing.T, method, path string, body any) (int, map[string]any, string) {
	t.Helper()
	text, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, os.Getenv("GATE_URL")+"/api/v1"+path, strings.NewReader(string(text)))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+os.Getenv("GATE_KEY"))
	response, err := (&http.Client{Timeout: time.Minute}).Do(request)
	if err != nil {
		return 0, nil, err.Error()
	}
	defer func() { _ = response.Body.Close() }()
	text, err = io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, err.Error()
	}
	var fields map[string]any
	_ = json.Unmarshal(text, &fields)
	return response.StatusCode, fields, string(text)
}

// must asks for something that has to be done.
func must(t *testing.T, method, path string, body any) map[string]any {
	t.Helper()
	status, fields, text := ask(t, method, path, body)
	if status < 200 || status > 299 {
		t.Fatalf("%s %s: %d %s", method, path, status, text)
	}
	return fields
}

func kubectl(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), os.Getenv("GATE_KUBECTL"), args...)
	command.Stdin = strings.NewReader(stdin)
	var said strings.Builder
	command.Stderr = &said
	out, err := command.Output()
	if err != nil {
		t.Fatalf("kubectl %s: %v\n%s%s", strings.Join(args, " "), err, out, said.String())
	}
	return strings.TrimSpace(string(out))
}

func within(t *testing.T, limit time.Duration, what string, check func() string) time.Duration {
	t.Helper()
	for began := time.Now(); ; time.Sleep(time.Second) {
		problem := check()
		if problem == "" {
			return time.Since(began)
		}
		if time.Since(began) > limit {
			t.Fatalf("waited %s for %s: %s", limit, what, problem)
		}
	}
}

func at(name string) string { return "/projects/" + project + "/databases/" + name }

func get(fields map[string]any, path ...string) string {
	var v any = fields
	for _, p := range path {
		m, _ := v.(map[string]any)
		v = m[p]
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// change asks for a change of a database, and waits until its operation is over.
func change(t *testing.T, name string, body map[string]any) {
	t.Helper()
	before := get(must(t, "GET", at(name), nil), "operation", "name")
	must(t, "PATCH", at(name), body)
	took := within(t, 15*time.Minute, fmt.Sprintf("%s to become %v", name, body), func() string {
		_, db, text := ask(t, "GET", at(name), nil)
		if get(db, "operation", "phase") == "Failed" {
			t.Fatal(text)
		}
		if get(db, "operation", "name") == before || get(db, "operation", "phase") != "Succeeded" {
			return text
		}
		return ""
	})
	t.Logf("%s: %v took %s", name, body, took.Round(time.Second))
}

func ready(t *testing.T, name string) time.Duration {
	t.Helper()
	return within(t, 15*time.Minute, "the database "+name, func() string {
		if _, db, text := ask(t, "GET", at(name), nil); get(db, "status", "phase") != "Ready" {
			return text
		}
		return ""
	})
}

func sql(t *testing.T, name, statement string) string {
	t.Helper()
	return get(must(t, "POST", at(name)+"/sql", map[string]any{"statement": statement, "allowChanges": true}), "rows")
}

// publish puts a minor version of Postgres 18 in the catalog, and returns the one that was there.
func publish(t *testing.T, version, image string) (string, string) {
	t.Helper()
	catalog := must(t, "GET", "/catalog", nil)
	delete(catalog, "$schema")
	versions, _ := catalog["versions"].([]any)
	for _, v := range versions {
		if v, _ := v.(map[string]any); v["major"] == "18" {
			wasVersion, wasImage := get(v, "version"), get(v, "image")
			v["version"], v["image"] = version, image
			must(t, "PUT", "/catalog", catalog)
			return wasVersion, wasImage
		}
	}
	t.Fatal("Postgres 18 is not in the catalog")
	return "", ""
}

// application is a pod that has the Secret of a credential and nothing else. Four writers insert a
// row over and over, each with a connection of its own, and give up on it after 3 seconds.
func application(t *testing.T, image string) {
	t.Helper()
	pod := map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"namespace": apps, "name": app}, "spec": map[string]any{
		"terminationGracePeriodSeconds": 1, "containers": []any{map[string]any{"name": "app", "image": image,
			"command": []string{"bash", "-c", `export PGCONNECT_TIMEOUT=2
until psql "$URI" -qc 'create table if not exists written (at timestamptz default now())'; do sleep 1; done
for w in 1 2 3 4; do
  while :; do timeout 3 psql "$URI" -qc 'insert into written default values' && date +%s%N >>/tmp/$w; done 2>/dev/null &
done
wait`},
			"resources": map[string]any{"requests": map[string]any{"cpu": "100m", "memory": "64Mi"}, "limits": map[string]any{"memory": "256Mi"}},
			"env":       []any{map[string]any{"name": "URI", "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": app, "key": "uri"}}}}}}}}
	text, err := json.Marshal(pod)
	if err != nil {
		t.Fatal(err)
	}
	kubectl(t, string(text), "apply", "-f", "-")
	kubectl(t, "", "-n", apps, "wait", "--for=condition=Ready", "pod/"+app, "--timeout=300s")
}

// clock is the time in the application, in nanoseconds.
func clock(t *testing.T) string {
	t.Helper()
	return kubectl(t, "", "-n", apps, "exec", app, "--", "date", "+%s%N")
}

// longest is the longest that one of the writers could not write since then.
func longest(t *testing.T, since string) time.Duration {
	t.Helper()
	time.Sleep(4 * time.Second)
	out := kubectl(t, "", "-n", apps, "exec", app, "--", "bash", "-c", `for w in 1 2 3 4; do awk -v from=`+since+` '$1 >= from { n++; if (last && $1 - last > most) most = $1 - last; last = $1 } END { print n + 0, int(most / 1e6) }' /tmp/$w; done`)
	var most int
	for line := range strings.Lines(out) {
		var n, gap int
		if _, err := fmt.Sscan(line, &n, &gap); err != nil || n < 5 {
			t.Fatalf("a writer does not write: %q, %v", out, err)
		}
		most = max(most, gap)
	}
	return time.Duration(most) * time.Millisecond
}

func TestGate(t *testing.T) {
	for _, name := range []string{"GATE_URL", "GATE_KEY", "GATE_KUBECTL", "GATE_APPS", "GATE_SYSTEM", "GATE_STORE_URL", "GATE_STORE_KEY", "GATE_STORE_SECRET"} {
		if os.Getenv(name) == "" {
			t.Fatal(name + " is not set")
		}
	}
	if me := must(t, "GET", "/me", nil); get(me, "administrator") != "true" {
		t.Fatal("the key is not one of a platform administrator")
	}
	must(t, "POST", "/object-stores", map[string]any{"name": "gate", "endpointURL": os.Getenv("GATE_STORE_URL"), "bucket": "backups", "region": "us-east-1",
		"keys": map[string]string{"accessKeyID": os.Getenv("GATE_STORE_KEY"), "secretAccessKey": os.Getenv("GATE_STORE_SECRET")}})
	within(t, time.Minute, "the project", func() string {
		status, _, text := ask(t, "POST", "/projects", map[string]any{"name": project, "objectStore": "gate"})
		if status != http.StatusCreated {
			return text
		}
		return ""
	})
	must(t, "PUT", "/namespaces/"+apps, nil)

	// An older minor version, for the upgrade.
	const older = "18.6"
	version, image := publish(t, older, "ghcr.io/cloudnative-pg/postgresql:"+older+"-minimal-trixie")
	published := false
	t.Cleanup(func() {
		if !published {
			publish(t, version, image)
		}
	})

	databases := []struct{ name, flavor, shape, version string }{
		{"standard-single", "standard", "single", "18"}, {"standard-ha", "standard", "highly-available", "18"},
		{"vector-single", "vector", "single", "19"}, {"vector-ha", "vector", "highly-available", "19"},
	}
	step := func(name string, f func(t *testing.T)) {
		if !t.Run(name, f) {
			t.FailNow() // The next ones need it.
		}
	}
	step("both flavors in both shapes", func(t *testing.T) {
		for _, d := range databases {
			within(t, time.Minute, d.name+" to be accepted", func() string {
				status, _, text := ask(t, "POST", "/projects/"+project+"/databases", map[string]any{"name": d.name, "preset": "small", "storage": "1Gi", "flavor": d.flavor, "shape": d.shape,
					"deletionProtection": false, "postgres": map[string]any{"version": d.version}})
				if status != http.StatusCreated {
					return text
				}
				return ""
			})
		}
		began := time.Now()
		for _, d := range databases {
			ready(t, d.name)
			db := must(t, "GET", at(d.name), nil)
			t.Logf("%s: Postgres %s, %s of %s instances, ready %s after the last was asked for", d.name, get(db, "runningVersion"), get(db, "readyInstances"), get(db, "instances"), time.Since(began).Round(time.Second))
			if want := map[string]string{"single": "1", "highly-available": "2"}[d.shape]; get(db, "readyInstances") != want {
				t.Errorf("%s has %s instances", d.name, get(db, "readyInstances"))
			}
			if d.flavor == "vector" {
				if got := sql(t, d.name, "select '[1,2]'::vector <-> '[1,3]'::vector"); got != "[[1]]" {
					t.Errorf("%s: %s", d.name, got)
				}
			}
		}
	})
	const main = "standard-ha"
	step("a credential in a labelled namespace, and a connection from it", func(t *testing.T) {
		status, _, text := ask(t, "POST", at(main)+"/credentials", map[string]any{"name": app, "access": "owner", "application": map[string]string{"namespace": "default"}})
		if status != http.StatusUnprocessableEntity {
			t.Errorf("in a namespace without the label: %d %s", status, text)
		}
		_, _, text = ask(t, "POST", at(main)+"/credentials", map[string]any{"name": app, "access": "owner", "application": map[string]string{"namespace": apps}})
		if strings.Contains(text, "password") || strings.Contains(text, "postgresql://") {
			t.Error("the answer has a credential")
		}
		within(t, 2*time.Minute, "the credential", func() string {
			_, c, text := ask(t, "GET", at(main)+"/credentials/"+app, nil)
			if get(c, "status", "phase") != "Ready" {
				return text
			}
			return ""
		})
		application(t, image)
		time.Sleep(5 * time.Second)
		t.Logf("the application writes; the longest between two writes of one writer is %s", longest(t, "0"))
	})
	step("resize", func(t *testing.T) {
		since := clock(t)
		change(t, main, map[string]any{"preset": "medium"})
		away := longest(t, since)
		t.Logf("a client could not write for at most %s", away)
		if away > target {
			t.Errorf("that is more than %s", target)
		}
		change(t, main, map[string]any{"storage": "2Gi"})
	})
	step("a minor upgrade in a window", func(t *testing.T) {
		publish(t, version, image)
		published = true
		within(t, 3*time.Minute, "the upgrade to wait for its window", func() string {
			_, db, text := ask(t, "GET", at(main), nil)
			if get(db, "upgrade", "version") != version || get(db, "upgrade", "dueAt") == "" {
				return text
			}
			return ""
		})
		if got := get(must(t, "GET", at(main), nil), "runningVersion"); got != older {
			t.Errorf("it runs %s before its window", got)
		}
		since := clock(t)
		// A window that is open now, and past the first half hour over which databases begin.
		opened := time.Now().UTC().Add(-40 * time.Minute)
		must(t, "PATCH", at(main), map[string]any{"maintenanceWindow": map[string]string{"day": strings.ToLower(opened.Weekday().String()), "startUTC": opened.Format("15:04")}})
		took := within(t, 15*time.Minute, "the upgrade", func() string {
			_, db, text := ask(t, "GET", at(main), nil)
			if get(db, "runningVersion") != version || get(db, "operation", "phase") != "Succeeded" {
				return text
			}
			return ""
		})
		away := longest(t, since)
		t.Logf("it took %s, and a client could not write for at most %s", took.Round(time.Second), away)
		if away > target {
			t.Errorf("that is more than %s", target)
		}
	})
	step("stop and start", func(t *testing.T) {
		sql(t, "standard-single", "create table kept (x int)")
		sql(t, "standard-single", "insert into kept values (7)")
		change(t, "standard-single", map[string]any{"state": "stopped"})
		change(t, "standard-single", map[string]any{"state": "running"})
		if got := sql(t, "standard-single", "select x from kept"); got != "[[7]]" {
			t.Error(got)
		}
	})
	step("restore to a point in time", func(t *testing.T) {
		sql(t, main, "create table orders (id int primary key)")
		sql(t, main, "insert into orders values (1)")
		time.Sleep(2 * time.Second)
		point := strings.Trim(sql(t, main, `select to_char(clock_timestamp() at time zone 'utc', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`), "[]")
		time.Sleep(2 * time.Second)
		sql(t, main, "insert into orders values (2)")
		within(t, 10*time.Minute, "that moment to be restorable", func() string {
			status, _, text := ask(t, "POST", "/projects/"+project+"/restores", map[string]any{"database": main, "name": "as-it-was", "pointInTime": point})
			if status != http.StatusCreated {
				return text
			}
			return ""
		})
		t.Logf("the restored database was ready after %s", ready(t, "as-it-was").Round(time.Second))
		if got := sql(t, "as-it-was", "select id from orders order by id"); got != "[[1]]" {
			t.Errorf("it has %s", got)
		}
		if got := sql(t, "as-it-was", "select count(*) from pg_roles where starts_with(rolname, 'cred_')"); got != "[[0]]" {
			t.Errorf("%s credentials of the source are in it", got)
		}
	})
	step("refused when over quota", func(t *testing.T) {
		status, _, text := ask(t, "POST", "/projects/"+project+"/databases", map[string]any{"name": "too-large", "preset": "small", "storage": "10Ti", "postgres": map[string]any{"version": "18"}})
		if status < 400 || status > 499 || !strings.Contains(text, "requested") || !strings.Contains(text, "available of") {
			t.Errorf("%d %s", status, text)
		}
		t.Log(text)
	})
	step("databases serve with the control plane gone", func(t *testing.T) {
		parts := []string{"isotope-controller", "isotope-api", "isotope-mcp", "isotope-console"}
		scale := func(replicas int) {
			kubectl(t, "", append([]string{"-n", os.Getenv("GATE_SYSTEM"), "scale", "deployment", "--replicas=" + strconv.Itoa(replicas)}, parts...)...)
		}
		t.Cleanup(func() {
			if t.Failed() {
				scale(2)
			}
		})
		scale(0)
		within(t, 2*time.Minute, "every part to stop", func() string {
			return kubectl(t, "", "-n", os.Getenv("GATE_SYSTEM"), "get", "pods", "-l", "app.kubernetes.io/name in ("+strings.Join(parts, ",")+")", "-o", "name")
		})
		if status, _, _ := ask(t, "GET", at(main), nil); status == http.StatusOK {
			t.Fatal("the API still answers")
		}
		since := clock(t)
		time.Sleep(30 * time.Second)
		t.Logf("the application wrote for half a minute without Isotope; the longest between two writes of one writer is %s", longest(t, since))
		scale(2)
		for _, name := range parts {
			kubectl(t, "", "-n", os.Getenv("GATE_SYSTEM"), "rollout", "status", "deployment/"+name, "--timeout=300s")
		}
		within(t, 2*time.Minute, "the API to be back", func() string {
			if status, _, text := ask(t, "GET", at(main), nil); status != http.StatusOK {
				return text
			}
			return ""
		})
	})
}
