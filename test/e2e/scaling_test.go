//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// target is property S2: the longest that a minor upgrade or a resize may keep a highly
// available database from being written to.
const target = 10 * time.Second

// startWriters has four writers in the client's pod write through the pooler, each time over a
// new connection, as in docs/p0/switchover.sh. What it returns gives the longest and the usual
// time that one went without a commit, since the last time it was asked.
func startWriters(t *testing.T, name, host string) func(t *testing.T) (longest, usual time.Duration, during string) {
	t.Helper()
	pod := "client-" + name
	in := func(t *testing.T, script string) string {
		t.Helper()
		return must(t, "exec", pod, "--", "bash", "-c", script)
	}
	in(t, fmt.Sprintf(`psql "host=%[1]s user=%[2]s dbname=%[2]s sslmode=require" -qc 'create table written (at timestamptz default now())'
for w in 1 2 3 4; do
  while :; do
    PGCONNECT_TIMEOUT=2 timeout 3 psql "host=%[1]s user=%[2]s dbname=%[2]s sslmode=require" -qc 'insert into written default values' 2>/dev/null && date +%%s%%N >>/tmp/$w
  done </dev/null >/dev/null 2>&1 &
done
while sleep 1; do
  echo "$(date +%%s) $(awk '/^some/ { sub("total=", "", $5); printf "%%s ", $5 }' /proc/pressure/io /proc/pressure/cpu)"
done </dev/null >/tmp/pressure 2>/dev/null &`, host, name))
	from := "0"
	return func(t *testing.T) (time.Duration, time.Duration, string) {
		t.Helper()
		var gaps []int
		var start, first int
		for line := range strings.Lines(in(t, `for w in 1 2 3 4; do awk -v from=`+from+` '$1 >= from { if (last) print int(($1 - last) / 1e6), int(last / 1e9); last = $1 }' /tmp/$w; done`)) {
			var gap, at int
			_, err := fmt.Sscan(line, &gap, &at)
			if err != nil {
				t.Fatal(err)
			}
			if first == 0 || at < first {
				first = at
			}
			if len(gaps) == 0 || gap > slices.Max(gaps) {
				start = at
			}
			gaps = append(gaps, gap)
		}
		from = in(t, "date +%s%N")
		if len(gaps) < 20 {
			t.Fatalf("the writers do not write: %d commits", len(gaps))
		}
		slices.Sort(gaps)
		longest := gaps[len(gaps)-1]
		together := in(t, fmt.Sprintf(`sort -n /tmp/[1-4] | awk -v from=%d '$1 >= from * 1e9 { if (last && $1 - last > most) most = $1 - last; last = $1 } END { printf "%%d", most / 1e6 }'`, first))
		// How long something on this machine waited for its disk or processor meanwhile. It tells a
		// database that was away from a machine that was too busy.
		during := in(t, fmt.Sprintf(`awk -v from=%d -v to=%d '$1 >= from && $1 <= to + 1 { if (!n++) { t = $1; io = $2; cpu = $3 } last = $1; i = $2; c = $3 }
END { if (last > t) printf "from %%s, for %%d s, something waited %%d%%%% of the time for the disk and %%d%%%% for a processor", strftime("%%T", t), last - t, (i - io) / (last - t) / 1e4, (c - cpu) / (last - t) / 1e4 }' /tmp/pressure`, start, start+longest/1000+1))
		return time.Duration(longest) * time.Millisecond, time.Duration(gaps[len(gaps)/2]) * time.Millisecond, "all of them for at most " + together + "ms; " + during
	}
}

// expandable has the cluster's volumes be on paper what is asked for. The storage of these test
// clusters is a directory, whose size nobody enforces and no driver changes, so the test says
// what a driver would. What a real one does is in docs/p0/hand-built-database.md.
func expandable(t *testing.T) {
	t.Helper()
	must(t, "patch", "storageclass", "standard", "-p", `{"allowVolumeExpansion":true}`)
}

// enlarge is that driver: it gives the volumes of a database the size they ask for.
func enlarge(t *testing.T, name, size string) {
	t.Helper()
	within(t, time.Minute, "the volumes of "+name+" to be asked to grow", func() string {
		for _, claim := range strings.Fields(must(t, "get", "pvc", "-l", "cnpg.io/cluster="+name, "-o", "jsonpath={range .items[*]}{.metadata.name}={.spec.resources.requests.storage}={.spec.volumeName} {end}")) {
			parts := strings.Split(claim, "=")
			if parts[1] != size {
				return parts[0] + " asks for " + parts[1]
			}
			capacity, _ := json.Marshal(map[string]any{"capacity": map[string]string{"storage": size}})
			must(t, "patch", "pv", parts[2], "-p", `{"spec":`+string(capacity)+`}`)
			must(t, "patch", "pvc", parts[0], "--subresource=status", "-p", `{"status":`+string(capacity)+`}`)
		}
		return ""
	})
}

func scaling(t *testing.T, c client.Client) {
	expandable(t)
	const name = "scales"
	key := client.ObjectKey{Namespace: namespace, Name: name}
	get := func(t *testing.T) *v1alpha1.Database {
		t.Helper()
		var db v1alpha1.Database
		if err := c.Get(t.Context(), key, &db); err != nil {
			t.Fatal(err)
		}
		return &db
	}
	change := func(t *testing.T, change func(*v1alpha1.DatabaseSpec)) {
		t.Helper()
		db := waitReady(t, c, name)
		before := db.DeepCopy()
		change(&db.Spec)
		if err := c.Patch(t.Context(), db, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
	}
	limit := resource.MustParse("2500Mi")
	if err := c.Create(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.DatabaseSpec{
		Preset: "half", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}); err != nil {
		t.Fatal(err)
	}
	first := waitReady(t, c, name).Status.Endpoints
	query := startClient(t, name)
	waited := startWriters(t, name, first.Pooled)
	time.Sleep(5 * time.Second)
	waited(t)
	// done checks what must hold after every change, and how long nothing could be written.
	done := func(t *testing.T, instances int, most time.Duration) {
		t.Helper()
		db := waitReady(t, c, name)
		time.Sleep(3 * time.Second)
		longest, usual, during := waited(t)
		t.Logf("a client could not write for at most %s, usually %s; %s", longest, usual, during)
		if longest > most {
			t.Errorf("a client could not write for %s, and %s is allowed", longest, most)
			t.Logf("the primary's log:\n%s", must(t, "logs", primary(t, name), "-c", "postgres", "--since=3m"))
			t.Logf("the poolers' logs:\n%s", must(t, "logs", "-l", "cnpg.io/poolerName="+name+"-pooled", "--since=3m", "--prefix", "--tail=200"))
		}
		// The read-only endpoint is there when there is a replica to read.
		now := *db.Status.Endpoints
		now.ReadOnly = first.ReadOnly
		if !equality.Semantic.DeepEqual(now, *first) {
			t.Errorf("the endpoints are now %+v", now)
		}
		if pods := strings.Fields(must(t, "get", "pods", "-l", "cnpg.io/podRole=instance,cnpg.io/cluster="+name, "-o", "name")); len(pods) != instances {
			t.Errorf("it runs as %v", pods)
		}
		if last := db.Status.LastOperation; last == nil || last.Phase != v1alpha1.OperationSucceeded {
			t.Errorf("the operation is %+v", last)
		}
	}
	const (
		// As long as it takes to connect again, when many run on one machine.
		none = 3 * time.Second
		// With poolers that come and go a client can need a second or third try to connect, of two
		// seconds each. A primary that restarts takes longer.
		brief = 6 * time.Second
	)

	started := func(t *testing.T) string {
		t.Helper()
		pod := primary(t, name)
		return pod + " " + must(t, "exec", pod, "-c", "postgres", "--", "psql", "-qAt", "-c", "select pg_postmaster_start_time()")
	}
	t.Run("single to highly available", func(t *testing.T) {
		before := started(t)
		change(t, func(s *v1alpha1.DatabaseSpec) { s.Shape = v1alpha1.ShapeHighlyAvailable })
		done(t, 2, brief)
		if now := started(t); now != before {
			t.Errorf("the primary restarted: it was %s, and is %s", before, now)
		}
		if nodes := strings.Fields(must(t, "get", "pods", "-l", "cnpg.io/podRole=instance,cnpg.io/cluster="+name, "-o", "jsonpath={.items[*].spec.nodeName}")); len(nodes) != 2 || nodes[0] == nodes[1] {
			t.Errorf("they are on %v", nodes)
		}
	})
	t.Run("another preset", func(t *testing.T) {
		change(t, func(s *v1alpha1.DatabaseSpec) { s.Preset = "half-more" })
		done(t, 2, target)
		if out, err := query(first.Pooled, verified, "show shared_buffers"); err != nil || out != "384MB" {
			t.Errorf("shared_buffers is %q, %v", out, err)
		}
	})
	t.Run("more storage", func(t *testing.T) {
		started := func() string {
			out, _ := query(first.Direct, verified, "select pg_postmaster_start_time()")
			return out
		}
		before := started()
		change(t, func(s *v1alpha1.DatabaseSpec) { s.Storage = resource.MustParse("1200Mi") })
		within(t, time.Minute, "it to wait for the volumes", func() string {
			if last := get(t).Status.LastOperation; !strings.Contains(last.Message, "0 of 2 volumes") {
				return fmt.Sprintf("%+v", last)
			}
			return ""
		})
		enlarge(t, name, "1200Mi")
		done(t, 2, none)
		if after := started(); before == "" || after != before {
			t.Errorf("started at %q, and again at %q", before, after)
		}
	})
	t.Run("highly available to single", func(t *testing.T) {
		change(t, func(s *v1alpha1.DatabaseSpec) { s.Shape = v1alpha1.ShapeSingle })
		done(t, 1, brief)
	})
	t.Run("read replicas, more than there are nodes, one, and none", func(t *testing.T) {
		// Of the three nodes, one takes no databases.
		change(t, func(s *v1alpha1.DatabaseSpec) { s.ReadReplicas = 2 })
		within(t, 3*time.Minute, "it to say what is missing", func() string {
			if db := get(t); db.Status.Phase != v1alpha1.PhaseFailed || !strings.Contains(db.Status.LastOperation.Message, "needs a node of its own") {
				return fmt.Sprintf("it is %s, and says %+v", db.Status.Phase, db.Status.LastOperation)
			}
			return ""
		})
		db := get(t)
		before := db.DeepCopy()
		db.Spec.ReadReplicas = 1
		if err := c.Patch(t.Context(), db, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
		done(t, 2, brief)
		if out, err := query(get(t).Status.Endpoints.ReadOnly, verified, "select pg_is_in_recovery()"); err != nil || out != "t" {
			t.Errorf("the read-only endpoint: %q, %v", out, err)
		}
		change(t, func(s *v1alpha1.DatabaseSpec) { s.ReadReplicas = 0 })
		done(t, 1, brief)
	})

	t.Run("automatic growth, up to its limit", func(t *testing.T) {
		change(t, func(s *v1alpha1.DatabaseSpec) { s.StorageGrowthLimit = &limit })
		waitReady(t, c, name)
		// Not logged, so that it is only in its tables and not in the backups.
		fill := func(table string, megabytes int) {
			t.Helper()
			if out, err := query(first.Direct, verified, fmt.Sprintf("create unlogged table %s as select repeat(md5(i::text), 250) as x, i from generate_series(1, 0) i; alter table %[1]s alter x set storage plain; insert into %[1]s select repeat(md5(i::text), 250), i from generate_series(1, %d) i", table, megabytes*128)); err != nil {
				t.Fatalf("%s: %v", out, err)
			}
		}
		fill("one", 950)
		within(t, 3*time.Minute, "it to grow", func() string {
			db := get(t)
			if db.Spec.Storage.String() != limit.String() {
				return fmt.Sprintf("it is %d%% full: %+v", db.Status.StorageUsedPercent, meta.FindStatusCondition(db.Status.Conditions, v1alpha1.ConditionStorage))
			}
			return ""
		})
		enlarge(t, name, limit.String())
		done(t, 1, none)
		if last := get(t).Status.LastOperation; last.Type != v1alpha1.OperationResize {
			t.Errorf("the operation is %+v", last)
		}
		if used := get(t).Status.StorageUsedPercent; used >= 80 {
			t.Errorf("it is still %d%% full", used)
		}
		grown := get(t).Generation
		fill("two", 1250)
		within(t, 3*time.Minute, "it to say that it is at its limit", func() string {
			storage := meta.FindStatusCondition(get(t).Status.Conditions, v1alpha1.ConditionStorage)
			if storage == nil || storage.Reason != "AtLimit" {
				return fmt.Sprintf("it says %+v", storage)
			}
			return ""
		})
		time.Sleep(5 * time.Second)
		if db := get(t); db.Generation != grown || db.Spec.Storage.String() != limit.String() {
			t.Errorf("it changed to %s", db.Spec.Storage.String())
		}
	})
}
