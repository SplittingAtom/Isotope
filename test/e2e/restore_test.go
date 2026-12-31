//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine/postgres"
)

func restores(t *testing.T, c client.Client) {
	const source = "origin"
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: source}, Spec: v1alpha1.DatabaseSpec{
		Preset: "half", Storage: resource.MustParse("1Gi"), Flavor: "vector", Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	if err := c.Create(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	waitReady(t, c, source)
	// The database and its owner have the name of the source in every copy.
	query := func(t *testing.T, name, statement string) string {
		t.Helper()
		return must(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "-d", source, "-v", "ON_ERROR_STOP=1", "-qAt", "-c", "set role "+source, "-c", statement)
	}
	issue := func(t *testing.T, name, database string) {
		t.Helper()
		// Its password is of no use here, and only the verifier of one is ever given.
		o := &v1alpha1.Credential{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.CredentialSpec{Database: database, Access: v1alpha1.AccessOwner, Person: &v1alpha1.PersonTarget{
			UserID: "ada", ExpiresAt: metav1.NewTime(time.Now().Add(time.Hour)), Verifier: "SCRAM-SHA-256$4096:c2FsdA==$c3RvcmVk:c2VydmVy"}}}
		if err := c.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
		within(t, time.Minute, "credential "+name, func() string {
			_ = c.Get(t.Context(), client.ObjectKeyFromObject(o), o)
			return isReady(&o.Status.Status, o.Generation)
		})
	}
	restored := func(t *testing.T, name string, from v1alpha1.RestoreSource, preset string) {
		t.Helper()
		from.Database = source
		r := &v1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.RestoreSpec{Source: from, Target: v1alpha1.RestoreTarget{Name: name, Preset: preset}}}
		removeAfter(t, c, name)
		start := time.Now()
		if err := c.Create(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		within(t, 8*time.Minute, "the restore "+name, func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(r), r); err != nil {
				return err.Error()
			}
			if r.Status.Phase == v1alpha1.PhaseFailed {
				t.Fatalf("it failed: %+v", r.Status.Conditions)
			}
			return isReady(&r.Status.Status, r.Generation)
		})
		t.Logf("%s restored in %s, to %s", name, time.Since(start).Round(time.Second), r.Status.RestoredTo)
		if roles := must(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "-qAt", "-c", "select count(*) from pg_roles where rolname like 'cred%'"); roles != "0" {
			t.Errorf("%s credentials of the source are in %s", roles, name)
		}
		if hba := must(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "-qAt", "-c", "select count(*) from pg_hba_file_rules where error is not null"); hba != "0" {
			t.Errorf("%s rules about who may connect are wrong", hba)
		}
		var made v1alpha1.Database
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &made); err != nil {
			t.Fatal(err)
		}
		if last := made.Status.LastOperation; last == nil || last.Type != v1alpha1.OperationRestore || last.Phase != v1alpha1.OperationSucceeded {
			t.Errorf("its operation is %+v", last)
		}
		if e := made.Status.Endpoints; e == nil || !strings.HasPrefix(e.Pooled, name+"-") {
			t.Errorf("its endpoints are %+v", e)
		}
	}

	issue(t, "of-origin", source)
	// A superuser of the source is none in what is restored from it.
	verifier, err := postgres.New().Verifier("only-in-this-test")
	if err != nil {
		t.Fatal(err)
	}
	root := &v1alpha1.Credential{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "root-of-origin"}, Spec: v1alpha1.CredentialSpec{Database: source, Access: v1alpha1.AccessSuperuser,
		Person: &v1alpha1.PersonTarget{UserID: "ada", ExpiresAt: metav1.NewTime(time.Now().Add(23 * time.Hour)), Verifier: verifier}}}
	if err := c.Create(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	within(t, time.Minute, "a superuser of the source", func() string {
		_ = c.Get(t.Context(), client.ObjectKeyFromObject(root), root)
		return isReady(&root.Status.Status, root.Generation)
	})
	query(t, source, "create table seen (what text); insert into seen values ('first')")
	named := &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "of-first"}, Spec: v1alpha1.BackupSpec{Database: source}}
	if err := c.Create(t.Context(), named); err != nil {
		t.Fatal(err)
	}
	within(t, 4*time.Minute, "the named backup", func() string {
		_ = c.Get(t.Context(), client.ObjectKeyFromObject(named), named)
		return isReady(&named.Status.Status, named.Generation)
	})
	within(t, 3*time.Minute, "the source to say what it can be restored to", func() string {
		_ = c.Get(t.Context(), client.ObjectKeyFromObject(db), db)
		if r := db.Status.Recovery; r == nil || r.EarliestPoint == nil {
			return fmt.Sprintf("%+v", r)
		}
		return ""
	})
	time.Sleep(2 * time.Second)
	query(t, source, "insert into seen values ('second')")
	time.Sleep(2 * time.Second)
	point := metav1.NewTime(time.Now().Truncate(time.Second))
	time.Sleep(2 * time.Second)

	t.Run("to a time after the last change of a quiet database, on less compute", func(t *testing.T) {
		restored(t, "quiet", v1alpha1.RestoreSource{PointInTime: &point}, "tiny")
		if got := query(t, "quiet", "select string_agg(what, ',') from seen"); got != "first,second" {
			t.Errorf("it has %q", got)
		}
	})
	query(t, source, "insert into seen values ('third')")
	t.Run("copies", func(t *testing.T) {
		for name, test := range map[string]struct {
			from v1alpha1.RestoreSource
			want string
		}{
			"at-a-time":     {v1alpha1.RestoreSource{PointInTime: &point}, "first,second"},
			"from-a-backup": {v1alpha1.RestoreSource{Backup: "of-first"}, "first"},
			// The last change is not in the store until the restore sees to it.
			"latest": {v1alpha1.RestoreSource{}, "first,second,third"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				restored(t, name, test.from, "tiny")
				if got := query(t, name, "select string_agg(what, ',') from seen"); got != test.want {
					t.Errorf("it has %q, want %q", got, test.want)
				}
				query(t, name, "insert into seen values ('here')")
				issue(t, "of-"+name, name)
			})
		}
	})
	if got := query(t, source, "select string_agg(what, ',') from seen"); got != "first,second,third" {
		t.Errorf("the source now has %q", got)
	}
	if out := must(t, "exec", primary(t, source), "-c", "postgres", "--", "psql", "-qAt", "-c", "select count(*) from pg_roles where rolname like 'cred%'"); out != "2" {
		t.Errorf("the source has %s credentials", out)
	}

	t.Run("a deleted database", func(t *testing.T) {
		query(t, source, "insert into seen values ('last')")
		if err := c.Delete(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		within(t, 5*time.Minute, "the source to be gone", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), db); !apierrors.IsNotFound(err) {
				return "it is " + string(db.Status.Phase)
			}
			return ""
		})
		restored(t, "revived", v1alpha1.RestoreSource{}, "")
		if got := query(t, "revived", "select string_agg(what, ',') from seen"); got != "first,second,third,last" {
			t.Errorf("it has %q", got)
		}
		var d v1alpha1.DeletedDatabase
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), &d); err != nil {
			t.Fatal(err)
		}
		// The very last time it says it can be restored to works too.
		restored(t, "to-the-end", v1alpha1.RestoreSource{PointInTime: d.Spec.LatestPoint}, "tiny")
	})
}
