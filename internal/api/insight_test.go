package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
)

// podLogs is what the operator writes for Postgres, between lines of its own.
func podLogs(_ context.Context, _, pod string, options *corev1.PodLogOptions) (string, error) {
	line := func(ago time.Duration, record string) string {
		return fmt.Sprintf(`{"level":"info","ts":%q,"logger":"postgres","msg":"record","logging_pod":%q,"record":{%s}}`, time.Now().Add(-ago).UTC().Format(time.RFC3339Nano), pod, record) + "\n"
	}
	if options.Container != "postgres" {
		return "", fmt.Errorf("there is no container %q", options.Container)
	}
	return `{"level":"info","ts":"2026-12-31T00:00:00Z","logger":"instance-manager","msg":"of the operator"}` + "\n" +
		line(3*time.Hour, `"error_severity":"LOG","message":"long ago"`) +
		line(2*time.Minute, `"error_severity":"LOG","message":"checkpoint complete"`) +
		line(time.Minute, `"error_severity":"ERROR","message":"relation \"lost\" does not exist","sql_state_code":"42P01","user_name":"cred_web","application_name":"shop","query":"alter role x password 'Hunter2' from lost"`) +
		"not JSON\n", nil
}

// prometheus answers every query with a line for a server, or for the database as a whole.
func (w *world) prometheus(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		query, now := r.FormValue("query"), time.Now().Unix()
		if strings.Contains(query, "seen") && strings.HasSuffix(r.URL.Path, "/query_range") {
			_ = json.NewEncoder(out).Encode(map[string]any{"status": "success", "data": map[string]any{"result": watched(r)}})
			return
		}
		metric := map[string]string{"pod": "mine-1"}
		if strings.HasPrefix(query, "max(") {
			metric = map[string]string{}
		}
		result := []any{map[string]any{"metric": metric, "values": [][]any{{now - 60, "1.5"}, {now, "2"}}}}
		switch {
		case strings.Contains(query, "broken"):
			out.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(out).Encode(map[string]string{"status": "error", "error": "it is broken"})
			return
		case strings.HasSuffix(r.URL.Path, "/query"):
			result = []any{map[string]any{"metric": metric, "value": []any{now, "100"}}}
		case strings.Contains(query, "replication_lag"):
			result = []any{}
		}
		_ = json.NewEncoder(out).Encode(map[string]any{"status": "success", "data": map[string]any{"result": result}})
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// watched is a day like others of the database "seen", which has a replica, for whoever looks at
// the console. Nothing was measured for a while in the middle of it.
func watched(r *http.Request) []any {
	from, _ := strconv.ParseFloat(r.FormValue("start"), 64)
	to, _ := strconv.ParseFloat(r.FormValue("end"), 64)
	step, _ := strconv.ParseFloat(r.FormValue("step"), 64)
	query := r.FormValue("query")
	line := func(metric map[string]string, value func(share float64) float64) any {
		var points [][]any
		for at := from; at <= to; at += step {
			if share := (at - from) / (to - from); share < 0.5 || share > 0.55 {
				points = append(points, []any{at, strconv.FormatFloat(value(share), 'f', -1, 64)})
			}
		}
		return map[string]any{"metric": metric, "values": points}
	}
	first, second := map[string]string{"pod": "seen-1"}, map[string]string{"pod": "seen-2"}
	wave := func(low, high, times float64) func(float64) float64 {
		return func(share float64) float64 { return low + (high-low)*(1+math.Sin(share*times*2*math.Pi))/2 }
	}
	pair := func(a, b func(float64) float64) []any { return []any{line(first, a), line(second, b)} }
	switch {
	case strings.Contains(query, "cpu_usage"):
		return pair(wave(0.1, 0.42, 3), wave(0.02, 0.09, 2))
	case strings.Contains(query, "memory_working"):
		return pair(wave(610<<20, 700<<20, 1), wave(420<<20, 450<<20, 1))
	case strings.Contains(query, "database_size"):
		return pair(func(at float64) float64 { return (0.55 + at*0.2) * (1 << 30) }, func(at float64) float64 { return (0.54 + at*0.2) * (1 << 30) })
	case strings.Contains(query, "backends"):
		return pair(func(at float64) float64 { return math.Round(wave(8, 31, 4)(at)) }, func(float64) float64 { return 2 })
	case strings.Contains(query, "xact"):
		return pair(wave(20, 140, 3), wave(1, 6, 2))
	case strings.Contains(query, "replication_lag"):
		return []any{line(second, wave(0, 0.08, 5))}
	}
	return []any{line(map[string]string{}, func(at float64) float64 { return (3 + at/24) * 86400 })}
}

// insight is what a viewer sees of a running database (ISO-32, ac-3).
func insight(t *testing.T, w *world) {
	for _, name := range []string{"mine", "broken"} {
		w.must(t, "key-member", "POST", "/projects/shop/databases", `{"name":"`+name+`","preset":"small","storage":"1Gi","postgres":{"version":"18"}}`, 201)
	}
	w.finish(t)
	const mine = "/projects/shop/databases/mine"
	eventually(t, "both to run", func() string {
		for _, name := range []string{"mine", "broken"} {
			if a := w.must(t, "key-member", "GET", "/projects/shop/databases/"+name, "", 200); a.at("runningVersion") == nil || a.at("status.phase") == "Pending" {
				return a.text
			}
		}
		return ""
	})

	a := w.must(t, "key-viewer", "GET", mine+"/metrics?range=6h&points=10", "", 200)
	var metrics struct {
		Available   bool
		StepSeconds int
		Series      []struct {
			Name  string
			Limit float64
			Lines []struct {
				Instance string
				Points   []struct{ Value float64 }
			}
		}
	}
	if err := json.Unmarshal([]byte(a.text), &metrics); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range metrics.Series {
		names = append(names, s.Name)
		switch {
		case s.Name == "replication-lag" && len(s.Lines) != 0, s.Name != "replication-lag" && (len(s.Lines) != 1 || len(s.Lines[0].Points) != 2 || s.Lines[0].Points[0].Value != 1.5),
			s.Name == "storage" && s.Limit != 1<<30, s.Name == "connections" && s.Limit != 100, s.Name == "cpu" && s.Limit <= 0, s.Name == "cpu" && s.Lines[0].Instance != "mine-1":
			t.Errorf("%+v", s)
		}
	}
	if !metrics.Available || metrics.StepSeconds != 2400 || strings.Join(names, " ") != "cpu memory storage connections transactions replication-lag recoverable-window" {
		t.Errorf("%v: %s", names, a.text)
	}
	if a := w.must(t, "key-viewer", "GET", "/projects/shop/databases/broken/metrics", "", 503); !strings.Contains(a.text, "Prometheus does not answer") || strings.Contains(a.text, "it is broken") {
		t.Error(a.text)
	}
	w.must(t, "key-viewer", "GET", mine+"/metrics?range=1y", "", 422)

	// Whatever runs there as a credential is counted, and Isotope's own statements are not.
	var owner *pgx.Conn
	eventually(t, "a server", func() (problem string) {
		var err error
		if owner, err = w.server.As(t.Context(), "mine", "", ""); err != nil {
			problem = err.Error()
		}
		return problem
	})
	defer func() { _ = owner.Close(t.Context()) }()
	for _, statement := range []string{"create role cred_web login password 'Hunter2'", "grant cred_web to current_user", "set role cred_web", "select 42 as of_the_shop", "select 43 as of_the_shop"} {
		if _, err := owner.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, order := range []string{"", "?order=calls", "?order=mean-time", "?order=rows&limit=100"} {
		a := w.must(t, "key-viewer", "GET", mine+"/top-queries"+order, "", 200)
		if !strings.Contains(a.text, `"select $1 as of_the_shop"`) || !strings.Contains(a.text, `"calls":2`) || strings.Contains(a.text, `"role":"isotope`) || strings.Contains(a.text, "Hunter2") {
			t.Error(a.text)
		}
	}
	w.must(t, "key-viewer", "GET", mine+"/top-queries?limit=1000", "", 422)

	a = w.must(t, "key-viewer", "GET", mine+"/logs", "", 200)
	for _, want := range []string{"long ago", "checkpoint complete", `relation \"lost\" does not exist`, `"code":"42P01"`, `"user":"cred_web"`, `password '***' from lost`, `"instances":["mine-1"]`} {
		if !strings.Contains(a.text, want) {
			t.Errorf("no %s in %s", want, a.text)
		}
	}
	if strings.Contains(a.text, "Hunter2") || strings.Contains(a.text, "of the operator") {
		t.Error(a.text)
	}
	if a := w.must(t, "key-viewer", "GET", mine+"/logs?severity=error", "", 200); strings.Contains(a.text, "checkpoint") || !strings.Contains(a.text, "42P01") {
		t.Error(a.text)
	}
	if a := w.must(t, "key-viewer", "GET", mine+"/logs?since="+time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), "", 200); strings.Contains(a.text, "long ago") || !strings.Contains(a.text, "checkpoint") {
		t.Error(a.text)
	}
	if a := w.must(t, "key-viewer", "GET", mine+"/logs?instance=mine-7", "", 200); !strings.Contains(a.text, `"items":[]`) {
		t.Error(a.text)
	}

	for _, what := range []string{"/metrics", "/top-queries", "/logs"} {
		w.must(t, "key-outsider", "GET", mine+what, "", 404)
	}
	w.must(t, "key-member", "PATCH", mine, `{"state":"stopped"}`, 200)
	w.finish(t)
	for _, what := range []string{"/top-queries", "/logs"} {
		if a := w.must(t, "key-viewer", "GET", mine+what, "", 409); !strings.Contains(a.text, "does not run now") {
			t.Error(a.text)
		}
	}
	w.must(t, "key-viewer", "GET", mine+"/metrics", "", 200)
}

func TestInsight(t *testing.T) {
	w := newWorld(t)
	w.operate(t)
	w.must(t, "key-admin", "POST", "/object-stores", goodStore, 201)
	eventually(t, "the store", func() string {
		if a := w.must(t, "key-admin", "GET", "/object-stores", "", 200); !strings.Contains(a.text, `"phase":"Ready"`) {
			return a.text
		}
		return ""
	})
	w.must(t, "key-admin", "POST", "/projects", `{"name":"shop","objectStore":"main","groups":{"owners":["Shop Leads"],"members":["Shop"],"viewers":["Support"]}}`, 201)
	eventually(t, "the project", func() string {
		if a := w.must(t, "key-admin", "GET", "/projects/shop", "", 200); a.at("status.phase") != "Ready" {
			return a.text
		}
		return ""
	})
	insight(t, w)
}
