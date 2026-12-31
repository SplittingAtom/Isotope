package isoctl

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The console can do everything that isoctl can (R-API-4): each command is an operation that the
// console uses too.
func TestTheConsoleHasAllOfIt(t *testing.T) {
	var source strings.Builder
	err := filepath.WalkDir("../../console/src", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".ts") && !strings.HasSuffix(path, ".tsx") || strings.Contains(path, ".test.") || d.Name() == "schema.ts" {
			return err
		}
		text, err := os.ReadFile(path)
		source.Write(text)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// The same thing by another way.
	instead := map[string]string{
		"get-project": "list-projects", "list-databases": "list-all-databases", "get-backup": "list-backups", "get-credential": "list-credentials",
		"get-restore": "list-restores", "get-upgrade-check": "list-upgrade-checks",
	}
	all, err := commands()
	if err != nil || len(all) < 50 {
		t.Fatalf("%d commands, %v", len(all), err)
	}
	used := map[string]bool{}
	for _, c := range all {
		used[c.name] = regexp.MustCompile(`\.` + c.method + `\(\s*"` + regexp.QuoteMeta(c.path) + `"`).MatchString(source.String())
	}
	for _, c := range all {
		if !used[c.name] && !used[instead[c.name]] {
			t.Errorf("the console does not use %s: %s %s", c.name, c.method, c.path)
		}
	}
}

func try(t *testing.T, url, in string, args ...string) (code int, out, problem string) {
	t.Helper()
	var o, e bytes.Buffer
	environment := map[string]string{"ISOTOPE_URL": url, "ISOTOPE_TOKEN": "s3cret"}
	code = Program{In: strings.NewReader(in), Out: &o, Err: &e, Environment: func(name string) string { return environment[name] },
		Run: func(context.Context, []string, []string) error { t.Error("psql was started"); return nil }}.Main(t.Context(), args)
	return code, o.String(), e.String()
}

func TestWhatIsSent(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.String() + " " + string(body)
		if r.Header.Get("Authorization") != "Bearer s3cret" {
			t.Error("there is no token")
		}
		if r.Method == http.MethodDelete {
			http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, `{"items":[{"project":"apps","name":"notes","status":{"phase":"Ready"},"size":3,"postgres":{"version":"18"}},{"name":"other","about":"two\nlines"}]}`)
	}))
	defer server.Close()
	for _, test := range []struct {
		in, want string
		args     []string
	}{
		{"", `POST /api/v1/projects/apps/databases {"backup":{"retentionDays":9},"deletionProtection":false,"name":"notes","postgres":{"extensions":["vector","citext"],"parameters":{"work_mem":"8MB"},"version":"18"}}`,
			[]string{"create-database", "apps", "--name", "notes", "--deletionProtection=false", "--backup.retentionDays", "9", "--postgres.version=18", "--postgres.extensions", "vector", "--postgres.extensions", "citext", "--postgres.parameters", `{"work_mem":"8MB"}`}},
		{"name: main\nkeys: {accessKeyId: a, secretAccessKey: b}\n", `POST /api/v1/object-stores {"bucket":"backups","keys":{"accessKeyId":"a","secretAccessKey":"b"},"name":"main"}`, []string{"create-object-store", "--from", "-", "--bucket", "backups"}},
		{"", "GET /api/v1/projects/a%2F..%2Fb/operations?database=notes&limit=5 ", []string{"list-operations", "--limit=5", "a/../b", "--database", "notes"}},
	} {
		if code, _, problem := try(t, server.URL, test.in, test.args...); code != 0 || got != test.want {
			t.Errorf("%v: %d %s\n got %s\nwant %s", test.args, code, problem, got, test.want)
		}
	}

	if _, out, _ := try(t, server.URL, "", "list-databases", "apps"); out != "NAME   ABOUT      PROJECT  SIZE  STATUS\nnotes  -          apps     3     Ready\nother  two lines  -        -     -\n" {
		t.Errorf("the table is\n%s", out)
	}
	_, out, _ := try(t, server.URL, "", "list-databases", "-o", "json", "apps")
	var parsed struct{ Items []any }
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || len(parsed.Items) != 2 {
		t.Errorf("the JSON is %s", out)
	}
	if code, _, problem := try(t, server.URL, "", "delete-database", "apps", "notes"); code != 1 || !strings.Contains(problem, "302 Found and not one of Isotope's") {
		t.Errorf("a redirect: %d %s", code, problem)
	}
}

func TestMistakesAreExplained(t *testing.T) {
	for want, args := range map[string][]string{
		"there is no command":           {"drop-everything"},
		"needs <project> <database>":    {"get-database", "apps"},
		"--readReplicas needs a number": {"create-database", "apps", "--readReplicas", "many"},
		"--postgres.parameters needs":   {"create-database", "apps", "--postgres.parameters", "work_mem"},
		"flag provided but not defined": {"create-object-store", "--keys.secretAccessKey", "x"},
		"-o is text or json":            {"list-projects", "-o", "xml"},
		"<database> is empty":           {"delete-database", "apps", ""},
		"a project and a database":      {"connect", "apps"},
	} {
		if code, _, problem := try(t, "https://isotope.example.com", "", args...); code != 2 || !strings.Contains(problem, want) {
			t.Errorf("%v: %d %s", args, code, problem)
		}
	}
	for _, address := range []string{"", "isotope.example.com", "http://isotope.example.com", "http://127.0.0.1.example.com"} {
		if code, _, problem := try(t, address, "", "get-me"); code != 2 || !strings.Contains(problem, "ISOTOPE_URL") || strings.Contains(problem, "s3cret") {
			t.Errorf("%q: %d %s", address, code, problem)
		}
	}
	if code, out, _ := try(t, "", "", "create-object-store", "--help"); code != 0 || !strings.Contains(out, "--from") || strings.Contains(out, "secretAccessKey") {
		t.Errorf("%d %s", code, out)
	}
}
