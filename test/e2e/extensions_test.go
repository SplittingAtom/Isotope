//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// extensions enables everything on offer on a database that was made without any, uses some of
// it, and takes it away again.
func extensions(t *testing.T, c client.Client) {
	var catalog v1alpha1.PostgresCatalog
	if err := c.Get(t.Context(), client.ObjectKey{Name: "default"}, &catalog); err != nil {
		t.Fatal(err)
	}
	for _, version := range catalog.Spec.Versions {
		t.Run(version.Major, func(t *testing.T) {
			t.Parallel()
			name := "extended-" + version.Major
			removeAfter(t, c, name)
			if err := c.Create(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
				Spec: v1alpha1.DatabaseSpec{Preset: "bigger", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: version.Major}}}); err != nil {
				t.Fatal(err)
			}
			waitReady(t, c, name)
			query := func(t *testing.T, statement string) string {
				t.Helper()
				out, err := sql(t, name, statement)
				if err != nil {
					t.Fatalf("%s: %s", statement, out)
				}
				return out
			}
			// What must be the same afterwards (S1).
			same := func(t *testing.T) string {
				t.Helper()
				return must(t, "get", "pod", name+"-1", "-o", `jsonpath={.spec.containers[?(@.name=="postgres")].image}`) + " " +
					must(t, "get", "pvc", name+"-1", "-o", "jsonpath={.metadata.uid}") + " " + query(t, "select sum(id), (select system_identifier from pg_control_system()) from kept")
			}
			enable := func(t *testing.T, names ...string) {
				t.Helper()
				var db v1alpha1.Database
				within(t, time.Minute, "the change to be accepted", func() string {
					if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &db); err != nil {
						return err.Error()
					}
					before := db.DeepCopy()
					db.Spec.Postgres.Extensions = names
					if err := c.Patch(t.Context(), &db, client.MergeFrom(before)); err != nil {
						return err.Error()
					}
					return ""
				})
			}
			query(t, "create table kept as select generate_series(1, 1000) as id")
			before := same(t)

			var all []string
			for _, e := range version.Extensions {
				all = append(all, e.Name)
			}
			enable(t, all...)
			waitReady(t, c, name)
			have := strings.Split(query(t, "select extname from pg_extension"), "\n")
			for _, want := range all {
				if !slices.Contains(have, want) {
					t.Errorf("%s is not enabled", want)
				}
			}
			for statement, want := range map[string]string{
				"select '[1,2]'::vector <-> '[1,2]'":                                                               "0",
				"select st_astext(st_transform(st_setsrid(st_point(0, 0), 4326), 3857))":                           "POINT(0 0)",
				"select count(*) from pgr_dijkstra('select 1 as id, 1 as source, 2 as target, 1.0 as cost', 1, 2)": "2",
				"show pgaudit.log": "ddl",
			} {
				if got := query(t, statement); got != want {
					t.Errorf("%s: %q, want %q", statement, got, want)
				}
			}
			if version.Major == "18" {
				query(t, "create table measured (at timestamptz not null, value int); select create_hypertable('measured', 'at'); drop table measured")
			}
			if after := same(t); after != before {
				t.Errorf("the image, volume and data were %s, and are now %s", before, after)
			}

			// Taking away what is in use has to leave it working.
			query(t, "create table items (embedding vector(2)); insert into items values ('[1,2]')")
			enable(t)
			within(t, 3*time.Minute, "the refusal", func() string {
				var db v1alpha1.Database
				if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &db); err != nil {
					return err.Error()
				}
				if last := db.Status.LastOperation; last == nil || last.Phase != v1alpha1.OperationFailed || !strings.Contains(last.Message, `"vector" could not be disabled, because something in the database uses it`) {
					return fmt.Sprintf("%+v", last)
				}
				return ""
			})
			if got := query(t, "select embedding from items"); got != "[1,2]" {
				t.Errorf("the vector is now %q", got)
			}
			query(t, "drop table items")
			waitReady(t, c, name)
			within(t, 3*time.Minute, "the images to be gone", func() string {
				out, _ := kubectl(t, "get", "pod", name+"-1", "-o", "jsonpath={.spec.volumes[?(@.image)].image.reference} {.status.conditions[?(@.type=='Ready')].status}")
				if out != "True" {
					return "got: " + out
				}
				return ""
			})
			if got := query(t, "select string_agg(extname, ',' order by extname) from pg_extension"); got != "pg_stat_statements,plpgsql" {
				t.Errorf("still enabled: %s", got)
			}
			if after := same(t); after != before {
				t.Errorf("the image, volume and data were %s, and are now %s", before, after)
			}
		})
	}
}
