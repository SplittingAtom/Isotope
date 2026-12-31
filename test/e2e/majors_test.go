//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/objectstore"
	"github.com/splittingatom/isotope/internal/operation"
)

// majors upgrades databases from Postgres 18 to 19 (ac-14 of the spec).
func majors(t *testing.T, c client.Client) {
	create := func(t *testing.T, name string, spec v1alpha1.DatabaseSpec) {
		t.Helper()
		spec.Preset, spec.Storage, spec.Postgres.Version = "half", resource.MustParse("1Gi"), "18"
		if err := c.Create(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: spec}); err != nil {
			t.Fatal(err)
		}
		waitReady(t, c, name)
	}
	get := func(t *testing.T, name string) *v1alpha1.Database {
		t.Helper()
		db := &v1alpha1.Database{}
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, db); err != nil {
			t.Fatal(err)
		}
		return db
	}
	upgrade := func(t *testing.T, name string) error {
		t.Helper()
		db := get(t, name)
		before := db.DeepCopy()
		db.Spec.Postgres.Version = "19"
		return c.Patch(t.Context(), db, client.MergeFrom(before))
	}
	ended := func(t *testing.T, name string) (last *v1alpha1.LastOperation) {
		t.Helper()
		var said string
		within(t, 12*time.Minute, "the upgrade of "+name, func() string {
			db := get(t, name)
			last = db.Status.LastOperation
			if last != nil && last.Message != said {
				said = last.Message
				t.Logf("%s: %s %s: %s", name, last.Type, last.Phase, said)
			}
			if last == nil || last.Type != v1alpha1.OperationMajorUpgrade || last.Name != operation.Change(db, db.Generation) || !operation.Finished(last.Phase) {
				return fmt.Sprintf("%+v", last)
			}
			return ""
		})
		return last
	}
	check := func(t *testing.T, name, database string, rehearse bool) *v1alpha1.UpgradeCheck {
		t.Helper()
		u := &v1alpha1.UpgradeCheck{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.UpgradeCheckSpec{Database: database, Version: "19", Rehearse: rehearse}}
		if err := c.Create(t.Context(), u); err != nil {
			t.Fatal(err)
		}
		within(t, 15*time.Minute, "the check "+name, func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(u), u); err != nil {
				return err.Error()
			}
			if u.Status.Phase != v1alpha1.PhaseReady && u.Status.Phase != v1alpha1.PhaseFailed {
				return isReady(&u.Status.Status, u.Generation)
			}
			return ""
		})
		return u
	}
	version := func(t *testing.T, name string) string {
		t.Helper()
		out, err := sql(t, name, "show server_version")
		if err != nil {
			t.Fatal(out, err)
		}
		major, _, _ := strings.Cut(out, ".")
		return major
	}

	t.Run("to the next one, rehearsed, and the way back", func(t *testing.T) {
		t.Parallel()
		const name = "epoch"
		create(t, name, v1alpha1.DatabaseSpec{Shape: v1alpha1.ShapeHighlyAvailable, Flavor: "vector", Postgres: &v1alpha1.PostgresSpec{}})
		if out, err := sql(t, name, "create table seen (what text primary key, at vector(3)); insert into seen values ('first', '[1,2,3]'); create table many as select g from generate_series(1, 10000) g"); err != nil {
			t.Fatal(out, err)
		}
		if u := check(t, "epoch-looked-at", name, false); u.Status.Phase != v1alpha1.PhaseReady || len(u.Status.Blockers) > 0 {
			t.Errorf("a check says %+v", u.Status)
		}
		within(t, 5*time.Minute, "the first backup", func() string {
			if r := get(t, name).Status.Recovery; r == nil || r.EarliestPoint == nil {
				return fmt.Sprintf("%+v", r)
			}
			return ""
		})
		u := check(t, "epoch-rehearsed", name, true)
		if u.Status.Phase != v1alpha1.PhaseReady || u.Status.Rehearsal.OutageSeconds <= 0 {
			t.Fatalf("a rehearsal says %+v, %+v", u.Status, u.Status.Rehearsal)
		}
		t.Logf("the copy did not serve for %d seconds", u.Status.Rehearsal.OutageSeconds)
		var databases v1alpha1.DatabaseList
		if err := c.List(t.Context(), &databases, client.InNamespace(namespace)); err != nil {
			t.Fatal(err)
		}
		for _, db := range databases.Items {
			if db.Annotations[v1alpha1.AnnotationRehearsal] == u.Name {
				t.Errorf("the copy %s is still there", db.Name)
			}
		}
		left, err := objectstore.Open(store(), storeKeys).Folders(t.Context(), project+"/")
		for _, folder := range left {
			if err != nil || strings.HasPrefix(folder, "rehearsal-"+string(u.UID)[:8]) {
				t.Errorf("the backups of the copy are still there: %s, %v", folder, err)
			}
		}
		if version(t, name) != "18" {
			t.Fatal("the rehearsal upgraded the database itself")
		}

		if out, err := sql(t, name, "insert into seen values ('last before', '[4,5,6]')"); err != nil {
			t.Fatal(out, err)
		}
		started := metav1.Now()
		if err := upgrade(t, name); err != nil {
			t.Fatal(err)
		}
		if last := ended(t, name); last.Phase != v1alpha1.OperationSucceeded {
			t.Fatalf("it ended with %+v", last)
		}
		db := get(t, name)
		moved := db.Status.MajorUpgrade
		if moved == nil || moved.ServingAt == nil || !strings.HasPrefix(db.Status.Version, "19.") || !strings.HasPrefix(moved.From, "18.") {
			t.Fatalf("it says %s, %+v", db.Status.Version, moved)
		}
		t.Logf("the database did not serve for %s", moved.ServingAt.Sub(moved.StoppedAt.Time))
		if version(t, name) != "19" {
			t.Error("it does not run 19")
		}
		if out, err := sql(t, name, "select string_agg(what, ',' order by at <-> '[1,2,3]') from seen"); err != nil || out != "first,last before" {
			t.Errorf("it has %q, %v", out, err)
		}
		if out, err := sql(t, name, "select count(*) from pg_stat_user_tables where last_analyze is null"); err != nil || out != "0" {
			t.Errorf("%q tables have no fresh statistics, %v", out, err)
		}
		if db.Status.ReadyInstances != 2 {
			t.Errorf("%d instances are ready", db.Status.ReadyInstances)
		}
		// A backup right before, in the folder of the version before, and a base backup after.
		if r := db.Status.Recovery; r == nil || r.EarliestPoint == nil || r.EarliestPoint.Before(moved.ServingAt) {
			t.Errorf("the new version can be restored to %+v", r)
		}
		var earlier v1alpha1.DeletedDatabase
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name + "-before-19"}, &earlier); err != nil {
			t.Fatal(err)
		}
		// The plugin removes the operator's records of the backups in the folder it has left. The
		// backups themselves are there: the first one, and the one from right before.
		kept, err := objectstore.Open(store(), storeKeys).Folders(t.Context(), earlier.Spec.Path+"/base/")
		if err != nil || len(kept) != 2 || slices.Max(kept) < started.UTC().Format("20060102T150405") {
			t.Errorf("the backups from before are %v, %v, and the upgrade was asked for at %v", kept, err, started.UTC())
		}
		if taken := must(t, "get", "backups.postgresql.cnpg.io", "-l", "isotope.splittingatom.io/database="+name, "-o", `jsonpath={range .items[*]}{.metadata.name} {.status.phase}{"\n"}{end}`); !strings.Contains(taken, name+"-19-first-1 completed") {
			t.Errorf("the backups since are:\n%s", taken)
		}
		if p := earlier.Spec.LatestPoint; p == nil || p.Before(&started) {
			t.Errorf("the version before can be restored to %v, and the upgrade was asked for at %v", p, started)
		}
		if out, err := sql(t, name, "insert into seen values ('after', '[7,8,9]')"); err != nil {
			t.Fatal(out, err)
		}

		// The way back is a new database.
		r := &v1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "epoch-back"}, Spec: v1alpha1.RestoreSpec{Source: v1alpha1.RestoreSource{Database: earlier.Name}, Target: v1alpha1.RestoreTarget{Name: "epoch-back", Shape: "single"}}}
		if err := c.Create(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		within(t, 8*time.Minute, "the way back", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(r), r); err != nil {
				return err.Error()
			}
			if r.Status.Phase == v1alpha1.PhaseFailed {
				t.Fatalf("it failed: %+v", r.Status.Conditions)
			}
			return isReady(&r.Status.Status, r.Generation)
		})
		if out := must(t, "exec", primary(t, "epoch-back"), "-c", "postgres", "--", "psql", "-d", name, "-qAt", "-c", "select current_setting('server_version_num')::int / 10000 || ':' || string_agg(what, ',' order by what) from seen"); out != "18:first,last before" {
			t.Errorf("the way back leads to %q", out)
		}
	})

	t.Run("with an extension that the next one has no image for", func(t *testing.T) {
		t.Parallel()
		const name = "series"
		create(t, name, v1alpha1.DatabaseSpec{Postgres: &v1alpha1.PostgresSpec{Extensions: []string{"timescaledb"}}})
		if out, err := sql(t, name, "create table seen (what regproc)"); err != nil {
			t.Fatal(out, err)
		}
		pods := must(t, "get", "pods", "-l", "cnpg.io/cluster="+name, "-o", "jsonpath={.items[*].metadata.uid}")
		u := check(t, "series-looked-at", name, false)
		said := strings.Join(u.Status.Blockers, "\n")
		if u.Status.Phase != v1alpha1.PhaseFailed || !strings.Contains(said, `the extension "timescaledb" has no image for Postgres 19`) || !strings.Contains(said, "public.seen.what (regproc)") {
			t.Errorf("a check says %+v", u.Status)
		}
		// These tests have no admission check, which would refuse it. The upgrade looks again by itself.
		if err := upgrade(t, name); err != nil {
			t.Fatal(err)
		}
		within(t, 2*time.Minute, "the upgrade to be given up", func() string {
			db := get(t, name)
			if u := db.Status.MajorUpgrade; u == nil || !strings.Contains(u.Failure, "Nothing was changed") || !strings.Contains(u.Failure, `the extension "timescaledb" has no image for Postgres 19`) {
				return fmt.Sprintf("%+v", u)
			}
			if db.Spec.Postgres.Version != "18" {
				return "it asks for " + db.Spec.Postgres.Version
			}
			return ""
		})
		waitReady(t, c, name)
		if now := must(t, "get", "pods", "-l", "cnpg.io/cluster="+name, "-o", "jsonpath={.items[*].metadata.uid}"); now != pods || version(t, name) != "18" {
			t.Error("something changed")
		}
	})

	t.Run("one that Postgres refuses", func(t *testing.T) {
		t.Parallel()
		const name = "refused"
		create(t, name, v1alpha1.DatabaseSpec{Postgres: &v1alpha1.PostgresSpec{}})
		if out, err := sql(t, name, "create table seen (what text); insert into seen values ('kept')"); err != nil {
			t.Fatal(out, err)
		}
		// Only a superuser can do this, and no check looks for it.
		super := func(statement string) {
			t.Helper()
			must(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "-v", "ON_ERROR_STOP=1", "-qAt", "-c", statement)
		}
		super("create database shut allow_connections false")
		if err := upgrade(t, name); err != nil {
			t.Fatal(err)
		}
		within(t, 8*time.Minute, "the upgrade to fail", func() string {
			db := get(t, name)
			if u := db.Status.MajorUpgrade; u == nil || u.Failure == "" {
				return fmt.Sprintf("%+v", db.Status.LastOperation)
			}
			return ""
		})
		within(t, 5*time.Minute, "the database to return", func() string {
			db := get(t, name)
			if db.Spec.Postgres.Version != "18" || !strings.HasPrefix(db.Status.Version, "18.") {
				return fmt.Sprintf("it asks for %s and runs %s", db.Spec.Postgres.Version, db.Status.Version)
			}
			return isReady(&db.Status.Status, db.Generation)
		})
		if out, err := sql(t, name, "insert into seen values ('since'); select string_agg(what, ',') from seen"); err != nil || out != "kept,since" || version(t, name) != "18" {
			t.Errorf("it has %q, %v", out, err)
		}
		if u := get(t, name).Status.MajorUpgrade; !strings.Contains(u.Failure, "databases must allow connections") || !strings.Contains(u.Failure, "with its data as it was") {
			t.Errorf("it says %+v", u)
		}
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name + "-before-19"}, &v1alpha1.DeletedDatabase{}); !apierrors.IsNotFound(err) {
			t.Errorf("an upgrade that failed left a version before: %v", err)
		}

		super("drop database shut")
		within(t, 2*time.Minute, "another try", func() string { return errorText(upgrade(t, name)) })
		if last := ended(t, name); last.Phase != v1alpha1.OperationSucceeded {
			t.Fatalf("it ended with %+v", last)
		}
		if out, err := sql(t, name, "select string_agg(what, ',') from seen"); err != nil || out != "kept,since" || version(t, name) != "19" {
			t.Errorf("it has %q, %v", out, err)
		}
	})
}
