package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/splittingatom/isotope/internal/isoctl"
)

// isoctl does what it is for on the project shop, whose database "orders" can be reached from outside.
func (w *world) isoctl(t *testing.T) {
	server := httptest.NewServer(w.mux)
	t.Cleanup(server.Close)
	var psql func(arguments []string, environment map[string]string) error
	do := func(key string, want int, args ...string) string {
		t.Helper()
		var out, problem bytes.Buffer
		environment := map[string]string{"ISOTOPE_URL": server.URL, "ISOTOPE_TOKEN": key}
		code := isoctl.Program{In: strings.NewReader(""), Out: &out, Err: &problem, Environment: func(name string) string { return environment[name] },
			Run: func(_ context.Context, arguments, environment []string) error {
				given := map[string]string{}
				for _, one := range environment {
					name, value, _ := strings.Cut(one, "=")
					given[name] = value
				}
				return psql(arguments, given)
			}}.Main(t.Context(), args)
		if code != want {
			t.Fatalf("isoctl %s: exit code %d, want %d: %s%s", strings.Join(args, " "), code, want, out.String(), problem.String())
		}
		return out.String() + problem.String()
	}

	// One operation runs on a database at a time.
	idle := func(name string) {
		t.Helper()
		eventually(t, "nothing to run on "+name, func() string {
			a := w.call(t, "key-member", "GET", "/projects/shop/databases/"+name, "")
			if a.at("status.phase") != "Ready" || a.at("operation.phase") != "Succeeded" {
				return a.text
			}
			return ""
		})
	}

	var made struct{ Name, Storage string }
	if err := json.Unmarshal([]byte(do("key-member", 0, "create-database", "shop", "--name", "by-hand", "--preset", "small", "--storage", "1Gi", "--postgres.version", "18", "-o", "json")), &made); err != nil || made.Name != "by-hand" {
		t.Errorf("it made %+v, %v", made, err)
	}
	if out := do("key-viewer", 0, "list-databases", "shop"); !strings.Contains(out, "\nby-hand") || !strings.Contains(out, "\norders") {
		t.Errorf("the list is\n%s", out)
	}
	if out := do("key-viewer", 1, "update-database", "shop", "by-hand", "--storage", "2Gi"); !strings.Contains(out, "your role is viewer") {
		t.Error(out)
	}
	idle("by-hand")
	do("key-member", 0, "update-database", "shop", "by-hand", "--storage", "2Gi")
	if out := do("key-viewer", 0, "get-database", "shop", "by-hand"); !strings.Contains(out, "storage: 2Gi") {
		t.Errorf("the database is\n%s", out)
	}
	if out := do("key-member", 1, "connect", "shop", "by-hand"); !strings.Contains(out, "cannot be reached from outside the cluster") || !strings.Contains(out, "on its Connect page in the console") {
		t.Error(out)
	}
	idle("by-hand")
	do("key-member", 0, "delete-database", "shop", "by-hand")

	for _, flavor := range []string{"standard", "vector"} {
		for _, shape := range []string{"single", "highly-available"} {
			name := flavor + "-" + shape
			do("key-member", 0, "create-database", "shop", "--name", name, "--flavor", flavor, "--shape", shape, "--preset", "small", "--storage", "1Gi", "--postgres.version", "18", "--deletionProtection=false")
			var db struct{ Flavor, Shape string }
			if err := json.Unmarshal([]byte(do("key-viewer", 0, "get-database", "shop", name, "-o", "json")), &db); err != nil || db.Flavor != flavor || db.Shape != shape {
				t.Errorf("%s is %+v, %v", name, db, err)
			}
			idle(name)
			do("key-member", 0, "delete-database", "shop", name)
		}
	}

	// The credential works while psql runs, and is gone afterwards, also when psql fails.
	var user, password string
	psql = func(arguments []string, environment map[string]string) error {
		user, password = environment["PGUSER"], environment["PGPASSWORD"]
		if !slices.Equal(arguments, []string{"-c", "select 1"}) || environment["PGHOST"] != "orders.shop.db.example.com" || environment["PGPORT"] != "443" || environment["PGSSLMODE"] != "require" || environment["PGDATABASE"] != "orders" {
			t.Errorf("psql was given %v, to %s:%s/%s, sslmode %s", arguments, environment["PGHOST"], environment["PGPORT"], environment["PGDATABASE"], environment["PGSSLMODE"])
		}
		conn, err := w.server.As(t.Context(), "orders", user, password)
		if err != nil {
			t.Errorf("the credential does not work: %v", err)
			return nil
		}
		return errors.Join(conn.Close(t.Context()), errors.New("psql did not like it"))
	}
	if out := do("key-member", 1, "connect", "shop", "orders", "--access", "read-write", "--", "-c", "select 1"); !strings.Contains(out, "psql did not like it") || password == "" || strings.Contains(out, password) {
		t.Errorf("it says %d bytes, with the password or without the problem", len(out))
	}
	eventually(t, "the credential to end", func() string {
		if conn, err := w.server.As(t.Context(), "orders", user, password); err == nil {
			_ = conn.Close(t.Context())
			return "it still works"
		}
		return ""
	})
	// An access token is for programs, which get no password.
	token, _ := w.must(t, "key-member", "POST", "/tokens", `{"name":"program","limits":{"project":"shop"},"expiresInDays":1}`, 201).at("secret").(string)
	if out := do(token, 1, "connect", "shop", "orders"); !strings.Contains(out, "shown to a person only") {
		t.Error(out)
	}
}
