//go:build e2e

package e2e

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// parameters sets everything the default policy allows to both ends of its range, on a real
// server of each version: one value it does not take, and it would not start.
func parameters(t *testing.T, c client.Client) {
	var policy v1alpha1.ParameterPolicy
	within(t, time.Minute, "the default policy", func() string {
		if err := c.Get(t.Context(), client.ObjectKey{Name: "default"}, &policy); err != nil {
			return err.Error()
		}
		return ""
	})
	low, high := map[string]string{}, map[string]string{}
	for _, r := range policy.Spec.Parameters {
		switch r.Type {
		case "boolean":
			low[r.Name], high[r.Name] = "off", "on"
		case "enum":
			low[r.Name], high[r.Name] = r.Values[0], r.Values[len(r.Values)-1]
		default:
			low[r.Name], high[r.Name] = r.Min, r.Max
		}
	}
	// The log has to fit the volume.
	low["max_wal_size"], high["min_wal_size"], high["max_wal_size"] = "128MB", "512MB", "1000MB"

	for _, major := range []string{"18", "19"} {
		t.Run(major, func(t *testing.T) {
			t.Parallel()
			name := "tuned-" + major
			removeAfter(t, c, name)
			if err := c.Create(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
				Spec: v1alpha1.DatabaseSpec{Preset: "bigger", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: major,
					Extensions: []string{"pg_trgm", "pgaudit", "vector"}, Parameters: low}}}); err != nil {
				t.Fatal(err)
			}
			waitReady(t, c, name)
			// As the server's own administrator: nobody else may read what is in its files.
			query := func(t *testing.T, statement string) string {
				t.Helper()
				return must(t, "exec", name+"-1", "-c", "postgres", "--", "psql", "-qAt", "-v", "ON_ERROR_STOP=1", "-d", name, "-c", statement)
			}
			// What the server has against its configuration, and what it has not taken yet.
			accepted := func(t *testing.T, wanted map[string]string) {
				t.Helper()
				if got := query(t, "select name, setting, error from pg_file_settings where error is not null"); got != "" {
					t.Errorf("not accepted: %s", got)
				}
				if got := query(t, "select name from pg_settings where pending_restart"); got != "" {
					t.Errorf("waiting for a restart: %s", got)
				}
				var differ []string
				for parameter, value := range wanted {
					differ = append(differ, fmt.Sprintf("('%s', '%s')", parameter, value))
				}
				if got := query(t, "select w.name, w.value, f.setting from (values "+strings.Join(differ, ", ")+") w (name, value) left join (select distinct on (name) name, setting from pg_file_settings where applied order by name, seqno desc) f using (name) where f.setting is distinct from w.value"); got != "" {
					t.Errorf("not what was asked for: %s", got)
				}
			}
			change := func(t *testing.T, to map[string]string) {
				t.Helper()
				within(t, time.Minute, "the change to be accepted", func() string {
					var db v1alpha1.Database
					if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &db); err != nil {
						return err.Error()
					}
					before := db.DeepCopy()
					db.Spec.Postgres.Parameters = to
					if err := c.Patch(t.Context(), &db, client.MergeFrom(before)); err != nil {
						return err.Error()
					}
					return ""
				})
				waitReady(t, c, name)
				var db v1alpha1.Database
				if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &db); err != nil {
					t.Fatal(err)
				}
				if last := db.Status.LastOperation; last == nil || last.Type != "update" || last.Phase != v1alpha1.OperationSucceeded {
					t.Errorf("the operation is %+v", last)
				}
			}
			started := func(t *testing.T) string { t.Helper(); return query(t, "select pg_postmaster_start_time()") }

			accepted(t, low)
			before := started(t)
			change(t, high)
			accepted(t, high)
			if started(t) == before {
				t.Error("it did not restart, and max_worker_processes is another")
			}

			// Without a restart: none of these says it needs one.
			before = started(t)
			light := maps.Clone(high)
			light["statement_timeout"], light["jit"], light["hnsw.ef_search"] = "30s", "off", "77"
			delete(light, "random_page_cost")
			change(t, light)
			accepted(t, light)
			if got := query(t, "select current_setting('hnsw.ef_search'), current_setting('random_page_cost'), current_setting('statement_timeout')"); got != "77|4|30s" {
				t.Errorf("the settings are %s", got)
			}
			if after := started(t); after != before {
				t.Errorf("started at %s, and again at %s", before, after)
			}
		})
	}
}
