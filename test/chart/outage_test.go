//go:build chart

package chart

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/splittingatom/isotope/internal/identity/catalysttest"
)

const orders = "/projects/shop/databases/orders"

// primary is the pod that has the database orders, and sql runs a statement there as a person at
// the server would, without Isotope.
func (j *journeys) primary(t *testing.T) string {
	t.Helper()
	return j.kubectl(t, "", "-n", "iso-shop", "get", "pods", "-l", "cnpg.io/cluster=orders,cnpg.io/instanceRole=primary", "-o", "jsonpath={.items[*].metadata.name}")
}

func (j *journeys) sql(t *testing.T, statement string) (string, error) {
	t.Helper()
	return j.run(t, "", "kubectl", "-n", "iso-shop", "exec", j.primary(t), "-c", "postgres", "--", "psql", "-qAt", "-d", "orders", "-c", statement)
}

// withoutCatalyst is R-INT-5.
func (j *journeys) withoutCatalyst(t *testing.T) {
	status, made, text := j.ask(t, "key-member", "POST", "/tokens", `{"name":"for the outage","limits":{"project":"shop"},"expiresInDays":1}`)
	token, _ := made["secret"].(string)
	if status != http.StatusCreated {
		t.Fatalf("%d %s", status, text)
	}
	j.catalyst.Set(func(c *catalysttest.Catalyst) { c.Down = true })
	defer j.catalyst.Set(func(c *catalysttest.Catalyst) { c.Down = false })
	began := time.Now()
	for _, credential := range []string{"key-member", key, token} {
		within(t, 3*time.Minute, "the API to let nobody in", func() string {
			if status, _, text := j.ask(t, credential, "GET", orders, ""); status != http.StatusServiceUnavailable {
				return fmt.Sprintf("%d %s", status, text)
			}
			return ""
		})
		if status, _, text := j.ask(t, credential, "PATCH", orders, `{"backup":{"retentionDays":9}}`); status != http.StatusServiceUnavailable {
			t.Errorf("a change without Catalyst: %d %s", status, text)
		}
	}
	t.Logf("nobody got in %s after Catalyst was gone", time.Since(began).Round(time.Second))
	if got := j.connects(t, "no-catalyst", "web-app", "select count(*) from orders"); got != "2" {
		t.Error(got)
	}
	j.catalyst.Set(func(c *catalysttest.Catalyst) { c.Down = false })
	within(t, time.Minute, "the API to let people in again", func() string {
		for _, credential := range []string{"key-member", token} {
			if status, _, text := j.ask(t, credential, "GET", orders, ""); status != http.StatusOK {
				return fmt.Sprintf("%d %s", status, text)
			}
		}
		return ""
	})
}

// withoutIsotope is ac-19.
func (j *journeys) withoutIsotope(t *testing.T) {
	const parts = "isotope-controller isotope-api isotope-mcp isotope-console"
	scale := func(replicas string) {
		t.Helper()
		j.kubectl(t, "", append([]string{"-n", system, "scale", "deployment", "--replicas=" + replicas}, strings.Fields(parts)...)...)
	}
	known := func(path string) string {
		status, _, text := j.ask(t, key, "GET", path, "")
		if status != http.StatusOK {
			t.Fatalf("%s: %d %s", path, status, text)
		}
		return text
	}
	names := func(path, field string) (all []string) {
		for _, part := range strings.Split(known(path), `"`+field+`":"`)[1:] {
			name, _, _ := strings.Cut(part, `"`)
			all = append(all, name)
		}
		return all
	}
	operations, entries, credentials := names("/projects/shop/operations?limit=200", "name"), names("/projects/shop/audit?limit=200", "at"), names(orders+"/credentials", "name")
	if len(operations) == 0 || len(entries) == 0 || len(credentials) == 0 {
		t.Fatalf("there is little to lose: %v %v %v", operations, entries, credentials)
	}

	// Something is under way when Isotope stops.
	if status, _, text := j.ask(t, "key-member", "POST", "/projects/shop/databases", `{"name":"late","preset":"small","storage":"1Gi","postgres":{"version":"18"}}`); status != http.StatusCreated {
		t.Fatalf("%d %s", status, text)
	}
	j.collect(t) // The logs go with the pods.
	scale("0")
	within(t, 2*time.Minute, "every part of Isotope to stop", func() string {
		return j.kubectl(t, "", "-n", system, "get", "pods", "-l", "app.kubernetes.io/name in ("+strings.ReplaceAll(parts, " ", ",")+")", "-o", "name")
	})
	if status, _, _ := j.ask(t, key, "GET", orders, ""); status == http.StatusOK {
		t.Fatal("the API still answers")
	}

	// An application goes on writing, and its database loses its primary.
	if got := j.connects(t, "without-isotope", "web-app", "insert into orders values (3, 'table') returning what"); got != "table" {
		t.Error(got)
	}
	j.collect(t)
	was, began := j.primary(t), time.Now()
	j.kubectl(t, "", "-n", "iso-shop", "delete", "pod", was, "--wait=false")
	within(t, 3*time.Minute, "another primary", func() string {
		if now := j.primary(t); now == "" || now == was {
			return "it is " + now
		}
		if out, err := j.sql(t, "select 1"); err != nil || out != "1" {
			return out
		}
		return ""
	})
	t.Logf("another primary answered after %s", time.Since(began).Round(time.Second))
	within(t, time.Minute, "the application to write there", func() string {
		if got := j.connects(t, "after-the-failover", "web-app", "insert into orders values (4, 'shelf') on conflict (id) do update set what = excluded.what returning what"); got != "shelf" {
			return got
		}
		return ""
	})
	time.Sleep(2 * time.Second)
	during, err := j.sql(t, "select to_char(clock_timestamp() at time zone 'utc', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"')")
	if err != nil {
		t.Fatal(during)
	}
	time.Sleep(2 * time.Second)
	segment, err := j.sql(t, "delete from orders where id = 4; select pg_walfile_name(pg_switch_wal())")
	if err != nil {
		t.Fatal(segment)
	}
	within(t, 3*time.Minute, "the log to be archived", func() string {
		out, err := j.sql(t, "select coalesce(last_archived_wal, '') >= '"+segment+"', last_archived_wal, failed_count from pg_stat_archiver")
		if err != nil || !strings.HasPrefix(out, "t|") {
			return segment + " is not: " + out
		}
		return ""
	})

	if seconds := j.kubectl(t, "", "-n", "iso-shop", "get", "pod", j.primary(t), "-o", "jsonpath={.spec.terminationGracePeriodSeconds}"); seconds != "300" {
		t.Errorf("an instance may take %s seconds to stop", seconds)
	}
	// The old primary comes back as the standby, still without Isotope. The operator leaves it
	// hanging for as long as an instance may take to stop.
	within(t, 8*time.Minute, "the standby to be back", func() string {
		out, err := j.sql(t, "select count(*) from pg_stat_replication where state = 'streaming'")
		if err != nil || out != "1" {
			return out
		}
		return ""
	})
	t.Logf("there was a standby again after %s", time.Since(began).Round(time.Second))

	scale("2")
	for _, name := range strings.Fields(parts) {
		j.kubectl(t, "", "-n", system, "rollout", "status", "deployment/"+name, "--timeout=180s")
	}
	// The ways in went with the pods.
	j.serve(t)
	missing := func(had, now []string) (gone []string) {
		for _, one := range had {
			if !strings.Contains(" "+strings.Join(now, " ")+" ", " "+one+" ") {
				gone = append(gone, one)
			}
		}
		return gone
	}
	for what, gone := range map[string][]string{
		"operations":    missing(operations, names("/projects/shop/operations?limit=200", "name")),
		"audit entries": missing(entries, names("/projects/shop/audit?limit=200", "at")),
		"credentials":   missing(credentials, names(orders+"/credentials", "name")),
	} {
		if len(gone) > 0 {
			t.Errorf("%s were lost: %v", what, gone)
		}
	}
	for _, name := range []string{"orders", "late"} {
		within(t, 8*time.Minute, "the database "+name, func() string {
			_, fields, text := j.ask(t, "key-member", "GET", "/projects/shop/databases/"+name, "")
			status, _ := fields["status"].(map[string]any)
			operation, _ := fields["operation"].(map[string]any)
			if status["phase"] != "Ready" || operation["phase"] != "Succeeded" {
				return text
			}
			return ""
		})
	}

	// What was written without Isotope can be restored with it.
	if status, _, text := j.ask(t, "key-member", "POST", "/projects/shop/restores", `{"database":"orders","name":"as-it-was","pointInTime":"`+during+`"}`); status != http.StatusCreated {
		t.Fatalf("%d %s", status, text)
	}
	within(t, 8*time.Minute, "the restored database", func() string {
		status, fields, text := j.ask(t, "key-member", "POST", "/projects/shop/databases/as-it-was/sql", `{"statement":"select string_agg(what, ' ' order by id) from orders"}`)
		if status != http.StatusOK {
			return text
		}
		if got := fmt.Sprint(fields["rows"]); got != "[[lamp chair table shelf]]" {
			t.Fatalf("it has %s", got)
		}
		return ""
	})
	// It is highly available, as orders is, and so is protected.
	if status, _, text := j.ask(t, "key-member", "PATCH", "/projects/shop/databases/as-it-was", `{"deletionProtection":false}`); status != http.StatusOK {
		t.Errorf("%d %s", status, text)
	}
	for _, name := range []string{"late", "as-it-was"} {
		if status, _, text := j.ask(t, "key-member", "DELETE", "/projects/shop/databases/"+name, ""); status != http.StatusOK && status != http.StatusAccepted {
			t.Errorf("%d %s", status, text)
		}
	}
}
