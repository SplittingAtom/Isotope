//go:build e2e

// Package e2e tests Isotope with a real CloudNativePG on a real cluster. Run it with: make e2e
package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/objectstore"
)

const (
	project   = "e2e"
	namespace = "iso-e2e"
	// As in traefik.yaml.
	externalDomain, externalPort = "db.example.com", "30443"
)

// storeKeys are those that hack/e2e.sh made up.
var storeKeys = objectstore.Keys{AccessKeyID: os.Getenv("E2E_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("E2E_SECRET_ACCESS_KEY")}

// store is the address of the object store, for the tests and the pods alike.
func store() v1alpha1.ObjectStoreSpec {
	return v1alpha1.ObjectStoreSpec{EndpointURL: os.Getenv("E2E_STORE"), Bucket: os.Getenv("E2E_BUCKET"), Region: os.Getenv("E2E_REGION"), Prefix: os.Getenv("E2E_PREFIX")}
}

// clearStore removes what the tests left in a store that outlasts them, all of it below their own prefix.
func clearStore(ctx context.Context) error {
	prefix := store().Prefix
	if prefix == "" {
		return nil // It goes with the cluster.
	}
	contents := objectstore.Open(store(), storeKeys)
	left, err := contents.List(ctx, prefix+"/")
	for _, o := range left {
		err = errors.Join(err, contents.Delete(ctx, o.Key))
	}
	return err
}

// lines collects everything the controller logs.
type lines struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *lines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

var logged lines

// start runs the controller for the length of the test and returns a client that may do
// anything, with an empty project.
func start(t *testing.T) (c client.Client, removeDatabases func(context.Context)) {
	t.Helper()
	config, err := ctrl.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(config.Host, "https://127.0.0.1:") {
		t.Fatalf("these tests create and delete at will, and run only on a local throwaway cluster; run them with: make e2e")
	}
	q := func(s string) *resource.Quantity { v := resource.MustParse(s); return &v }
	databases := int32(50)
	pods, err := kubernetes.NewForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := controller.New(config, controller.Options{Namespace: "isotope-system", MetricsAddress: ":" + metricsPort, NamespaceLabels: map[string]string{monitoringLabel: "true"}, Engines: engine.NewSet(postgres.New(postgres.WithMonitoring(), postgres.WithNamespaces(postgres.Namespaces{Isotope: "isotope-system", Operator: "cnpg-system", Monitoring: "iso-monitoring"}), postgres.WithDialer(forward), postgres.WithLogs(postgres.PodLogs(pods)), postgres.WithExternal(postgres.External{Domain: externalDomain, Port: 30443, EntryPoint: "websecure", Namespace: "iso-traefik"}))),
		Limits: v1alpha1.PlatformSettingsSpec{DefaultQuota: v1alpha1.Quota{CPU: q("50"), Memory: q("100Gi"), Storage: q("500Gi"), Databases: &databases}},
		Log:    slog.New(slog.NewTextHandler(io.Writer(&logged), &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan error, 1)
	go func() { done <- manager.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if t.Failed() {
			for line := range strings.Lines(logged.String()) {
				if strings.Contains(line, "level=ERROR") {
					t.Log(line)
				}
			}
		}
		if err := <-done; err != nil {
			t.Errorf("the controller stopped with: %v", err)
		}
	})
	scheme := kruntime.NewScheme()
	for _, add := range []func(*kruntime.Scheme) error{v1alpha1.AddToScheme, clientgoscheme.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c, err = client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	removeDatabases = func(ctx context.Context) {
		within(t, 5*time.Minute, "the databases to be gone", func() string {
			var left v1alpha1.DatabaseList
			err := c.List(ctx, &left)
			left.Items = slices.DeleteFunc(left.Items, func(db v1alpha1.Database) bool { return db.Namespace != namespace && db.Namespace != unluckyNamespace })
			if err != nil || len(left.Items) == 0 {
				return errorText(err)
			}
			var waits []string
			for i := range left.Items {
				db := &left.Items[i]
				remove(ctx, c, db)
				waits = append(waits, db.Name)
			}
			return strings.Join(waits, ", ")
		})
	}
	removeAll := func(ctx context.Context) {
		defer func() {
			if err := clearStore(ctx); err != nil {
				t.Errorf("the tests left something in the object store: %v", err)
			}
		}()
		for _, home := range []string{namespace, unluckyNamespace} {
			_ = c.DeleteAllOf(ctx, &v1alpha1.UpgradeCheck{}, client.InNamespace(home))
			_ = c.DeleteAllOf(ctx, &v1alpha1.Backup{}, client.InNamespace(home))
		}
		removeDatabases(ctx)
		for _, home := range []string{namespace, unluckyNamespace} {
			_ = c.DeleteAllOf(ctx, &v1alpha1.DeletedDatabase{}, client.InNamespace(home))
			p := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: strings.TrimPrefix(home, "iso-")}}
			_ = c.Delete(ctx, p)
			within(t, 3*time.Minute, "the project to be gone", func() string {
				if err := c.Get(ctx, client.ObjectKeyFromObject(p), p); !apierrors.IsNotFound(err) {
					return "it is still there"
				}
				return ""
			})
		}
	}
	removeAll(t.Context()) // What an earlier run left.
	t.Cleanup(func() { removeAll(ctx) })
	t.Cleanup(func() {
		if t.Failed() {
			explain(t)
		}
	})
	// Small enough for many on one machine. A second run finds it there.
	tiny := &v1alpha1.ComputePreset{ObjectMeta: metav1.ObjectMeta{Name: "tiny"}, Spec: v1alpha1.ComputePresetSpec{CPU: *q("100m"), Memory: *q("384Mi"),
		Postgres: v1alpha1.PostgresPreset{SharedBuffers: *q("64Mi"), EffectiveCacheSize: *q("256Mi"), WorkMem: *q("2Mi"), MaintenanceWorkMem: *q("16Mi"), MaxConnections: 50}}}
	// The defaults appear only while there is no preset, so they have to be first.
	within(t, time.Minute, "the presets of a new installation", func() string {
		if err := c.Get(t.Context(), client.ObjectKey{Name: "large"}, &v1alpha1.ComputePreset{}); err != nil {
			return err.Error()
		}
		return ""
	})
	bigger := tiny.DeepCopy()
	bigger.Name, bigger.Spec.Memory, bigger.Spec.Postgres.SharedBuffers = "bigger", *q("512Mi"), *q("96Mi")
	// The two that P0 measured a resize with (docs/p0/switchover.sh). The first is as small as the
	// smallest preset of a new installation. With a tenth of a CPU, as above, a server takes seconds
	// just to be promoted.
	half := &v1alpha1.ComputePreset{ObjectMeta: metav1.ObjectMeta{Name: "half"}, Spec: v1alpha1.ComputePresetSpec{CPU: *q("500m"), Memory: *q("1Gi"),
		Postgres: v1alpha1.PostgresPreset{SharedBuffers: *q("256Mi"), EffectiveCacheSize: *q("768Mi"), WorkMem: *q("4Mi"), MaintenanceWorkMem: *q("64Mi"), MaxConnections: 100}}}
	halfMore := half.DeepCopy()
	halfMore.Name, halfMore.Spec.Memory, halfMore.Spec.Postgres.SharedBuffers = "half-more", *q("1536Mi"), *q("384Mi")
	for _, preset := range []*v1alpha1.ComputePreset{tiny, bigger, half, halfMore} {
		if err := c.Create(t.Context(), preset); client.IgnoreAlreadyExists(err) != nil {
			t.Fatal(err)
		}
	}
	_ = c.Delete(t.Context(), &v1alpha1.ObjectStore{ObjectMeta: metav1.ObjectMeta{Name: "main"}})
	if _, err := objectstore.Register(t.Context(), c, objectstore.Open, "isotope-system", "main", store(), storeKeys); err != nil {
		t.Fatal(err)
	}
	p := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: project}, Spec: v1alpha1.ProjectSpec{ObjectStore: "main"}}
	if err := c.Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	// Kubernetes takes most of a minute to learn of kinds that were only just installed.
	within(t, 90*time.Second, "the project", func() string {
		_ = c.Get(t.Context(), client.ObjectKeyFromObject(p), p)
		return isReady(&p.Status.Status, p.Generation)
	})
	return c, removeDatabases
}

func remove(ctx context.Context, c client.Client, db *v1alpha1.Database) {
	if off := false; db.Spec.Protected() {
		before := db.DeepCopy()
		db.Spec.DeletionProtection = &off
		_ = c.Patch(ctx, db, client.MergeFrom(before))
	}
	_ = c.Delete(ctx, db)
}

// removeAfter removes databases when the test that uses them has passed. The parts together make
// more of them than a small machine has room for. After a failure they stay, to look at.
func removeAfter(t *testing.T, c client.Client, names ...string) {
	t.Helper()
	t.Cleanup(func() {
		if t.Failed() {
			return
		}
		ctx := context.WithoutCancel(t.Context())
		within(t, 5*time.Minute, strings.Join(names, " and ")+" to be gone", func() string {
			var left []string
			for _, name := range names {
				var db v1alpha1.Database
				if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &db); apierrors.IsNotFound(err) {
					continue
				} else if err != nil {
					return err.Error()
				}
				remove(ctx, c, &db)
				left = append(left, name)
			}
			return strings.Join(left, ", ")
		})
	})
}

// explain logs what a failure may have left stuck, before it is removed.
func explain(t *testing.T) {
	t.Helper()
	show := func(args ...string) string {
		out, _ := exec.CommandContext(context.WithoutCancel(t.Context()), "kubectl", append([]string{"-n", namespace}, args...)...).CombinedOutput()
		return string(out)
	}
	t.Log(show("get", "clusters.postgresql.cnpg.io,pods,jobs", "-o", "wide"))
	for line := range strings.Lines(show("get", "pods", "--no-headers", "-l", "cnpg.io/cluster")) {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[2] == "Completed" {
			continue
		}
		if ready, all, _ := strings.Cut(fields[1], "/"); ready != all {
			// A standby that does not start may be the fault of its primary, which is ready.
			for line := range strings.Lines(show("logs", "-l", "cnpg.io/instanceRole=primary,cnpg.io/cluster="+fields[0][:strings.LastIndex(fields[0], "-")], "--all-containers", "--tail=-1")) {
				if strings.Contains(line, `"level":"error"`) {
					t.Logf("the primary of %s: %s", fields[0], line)
				}
			}
			t.Logf("%s:\n%s\n%s", fields[0], show("get", "events", "--field-selector", "involvedObject.name="+fields[0]), show("logs", fields[0], "--all-containers", "--tail=40"))
		}
	}
}

// within waits until check has nothing to say. What it returns must have words of its own: the
// output of a command alone may be empty, and then counts as success.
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
		time.Sleep(500 * time.Millisecond)
	}
}

func isReady(s *v1alpha1.Status, generation int64) string {
	if s.Phase == v1alpha1.PhaseReady && s.ObservedGeneration == generation {
		return ""
	}
	ready := meta.FindStatusCondition(s.Conditions, v1alpha1.ConditionReady)
	if ready == nil {
		return "no status yet"
	}
	return fmt.Sprintf("%s, %s: %s", s.Phase, ready.Reason, ready.Message)
}

func waitReady(t *testing.T, c client.Client, name string) *v1alpha1.Database {
	t.Helper()
	db := &v1alpha1.Database{}
	within(t, 8*time.Minute, "database "+name, func() string {
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, db); err != nil {
			return err.Error()
		}
		return isReady(&db.Status.Status, db.Generation)
	})
	return db
}

func kubectl(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "kubectl", append([]string{"-n", namespace}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func must(t *testing.T, args ...string) string {
	t.Helper()
	out, err := kubectl(t, args...)
	if err != nil {
		t.Fatalf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func primary(t *testing.T, name string) string {
	t.Helper()
	return must(t, "get", "clusters.postgresql.cnpg.io", name, "-o", "jsonpath={.status.currentPrimary}")
}

// sql runs statements in the database, as its owner.
func sql(t *testing.T, name, statements string) (string, error) {
	t.Helper()
	return kubectl(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "-d", name, "-v", "ON_ERROR_STOP=1", "-qAt", "-c", `set role "`+name+`"`, "-c", statements)
}

// TestIsotope shares one controller and one project. Its parts run side by side, each with
// databases of its own. The one that measures how long clients cannot write runs by itself: beside
// the others on a small machine, a client can wait 20 seconds for a processor.
func TestIsotope(t *testing.T) {
	c, removeDatabases := start(t)
	t.Run("parts", func(t *testing.T) {
		t.Run("databases", func(t *testing.T) { t.Parallel(); databases(t, c) })
		t.Run("endpoints", func(t *testing.T) { t.Parallel(); endpoints(t, c) })
		t.Run("external", func(t *testing.T) { t.Parallel(); external(t, c) })
		t.Run("credentials", func(t *testing.T) { t.Parallel(); credentials(t, c) })
		t.Run("deletion", func(t *testing.T) { t.Parallel(); deletion(t, c) })
		t.Run("restores", func(t *testing.T) { t.Parallel(); restores(t, c) })
		t.Run("backups", func(t *testing.T) { t.Parallel(); backups(t, c) })
		t.Run("parameters", func(t *testing.T) { t.Parallel(); parameters(t, c) })
		t.Run("extensions", func(t *testing.T) { t.Parallel(); extensions(t, c) })
		t.Run("monitoring", func(t *testing.T) { t.Parallel(); monitoring(t, c) })
		t.Run("majors", func(t *testing.T) { t.Parallel(); majors(t, c) })
	})
	// The next parts measure how long a database is away. What the others left would share the
	// machine with it, and is kept only to look at after a failure.
	if !t.Failed() {
		removeDatabases(t.Context())
	}
	t.Run("scaling", func(t *testing.T) { scaling(t, c) })
	if !t.Failed() {
		removeDatabases(t.Context())
	}
	t.Run("upgrades", func(t *testing.T) { upgrades(t, c) })
}

func databases(t *testing.T, c client.Client) {
	type wanted struct{ flavor, shape, version string }
	var all []wanted
	for _, flavor := range []string{"standard", "vector"} {
		for _, shape := range []string{"single", "highly-available"} {
			for _, version := range []string{"18", "19"} {
				all = append(all, wanted{flavor, shape, version})
			}
		}
	}
	name := func(w wanted) string { return fmt.Sprintf("%s-%s-%s", w.flavor, w.shape[:4], w.version) }
	for _, w := range all {
		if err := c.Create(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name(w)}, Spec: v1alpha1.DatabaseSpec{
			Flavor: w.flavor, Shape: w.shape, Preset: "tiny", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: w.version}}}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("all", func(t *testing.T) {
		for _, w := range all {
			t.Run(name(w), func(t *testing.T) {
				t.Parallel()
				if w != all[0] { // The next test removes that one.
					removeAfter(t, c, name(w))
				}
				name, began := name(w), time.Now()
				db := waitReady(t, c, name)
				t.Logf("ready after %s", time.Since(began).Round(time.Second))

				if !strings.HasPrefix(db.Status.Version, w.version+".") {
					t.Errorf("status says version %q", db.Status.Version)
				}
				query := func(statement, want string) {
					t.Helper()
					if got, err := sql(t, name, statement); err != nil || got != want {
						t.Errorf("%s: got %q, %v; want %q", statement, got, err, want)
					}
				}
				query("select split_part(current_setting('server_version'), ' ', 1)", db.Status.Version)
				query("select string_agg(datname, ',' order by datname) from pg_database where not datistemplate and datname <> 'postgres'", name)
				query("select count(*) from pg_extension where extname = 'pg_stat_statements'", "1")
				query("select rolsuper or rolcreatedb or rolcreaterole or rolreplication or rolbypassrls from pg_roles where rolname = current_user", "f")
				if out, err := kubectl(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "host="+name+"-rw user="+name+" dbname="+name+" sslmode=disable connect_timeout=10", "-c", "select 1"); err == nil || !strings.Contains(out, "pg_hba.conf rejects connection") {
					t.Errorf("a connection without TLS: %q, %v", out, err)
				}
				if out, err := sql(t, name, "create database another"); err == nil || !strings.Contains(out, "permission denied to create database") {
					t.Errorf("the owner creating a second database: %q, %v", out, err)
				}
				if w.flavor == "vector" {
					query("create table items (embedding vector(2)); insert into items values ('[1,2]'); select embedding <-> '[1,2]' from items", "0")
				} else {
					query("select count(*) from pg_extension where extname = 'vector'", "0")
				}
				if w.shape == "single" {
					if db.Status.Instances != 1 {
						t.Errorf("%d instances", db.Status.Instances)
					}
					return
				}
				failsOver(t, c, name)
			})
		}
	})

	t.Run("a deleted database takes its cluster with it", func(t *testing.T) {
		gone := name(all[0])
		if err := c.Delete(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: gone}}); err != nil {
			t.Fatal(err)
		}
		within(t, 2*time.Minute, "its cluster and storage to be gone", func() string {
			out, _ := kubectl(t, "get", "clusters.postgresql.cnpg.io,pods,pvc", "-l", "cnpg.io/cluster="+gone, "-o", "name")
			return strings.TrimPrefix(out, "No resources found")
		})
	})
}

func failsOver(t *testing.T, c client.Client, name string) {
	t.Helper()
	nodes := strings.Fields(must(t, "get", "pods", "-l", "cnpg.io/podRole=instance,cnpg.io/cluster="+name, "-o", "jsonpath={.items[*].spec.nodeName}"))
	if len(nodes) != 2 || nodes[0] == nodes[1] {
		t.Errorf("the two instances are on %v", nodes)
	}
	if out, err := sql(t, name, "create table kept (id int); insert into kept values (1)"); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	// Replication is asynchronous, so the row has to have arrived for this to be fair.
	within(t, 30*time.Second, "the replica to catch up", func() string {
		out, err := kubectl(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "-qAt", "-c",
			"select count(*) from pg_stat_replication where replay_lsn >= pg_current_wal_lsn()")
		if err != nil || out != "1" {
			return "got: " + out
		}
		return ""
	})
	before := primary(t, name)
	must(t, "delete", "pod", before, "--wait=false")
	within(t, 2*time.Minute, "another primary", func() string {
		if now := primary(t, name); now == before {
			return "it is still " + now
		}
		return ""
	})
	waitReady(t, c, name)
	if got, err := sql(t, name, "insert into kept values (2); select count(*) from kept"); err != nil || got != "2" {
		t.Errorf("after the failover: %q, %v", got, err)
	}
}

func errorText(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}
