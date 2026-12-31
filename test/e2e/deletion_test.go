//go:build e2e

package e2e

import (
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
)

func deletion(t *testing.T, c client.Client) {
	const name = "leaving"
	key := client.ObjectKey{Namespace: namespace, Name: name}
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.DatabaseSpec{
		Preset: "tiny", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	if err := c.Create(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	waitReady(t, c, name)
	contents := objectstore.Open(store(), storeKeys)
	path := objectstore.Path(store().Prefix, project, name+"-"+string(db.UID)[:8]+"-"+db.Spec.Postgres.Version)
	set := func(t *testing.T, state string) {
		t.Helper()
		within(t, time.Minute, "the change", func() string {
			if err := c.Get(t.Context(), key, db); err != nil {
				return err.Error()
			}
			before := db.DeepCopy()
			db.Spec.State = state
			return errorText(c.Patch(t.Context(), db, client.MergeFrom(before)))
		})
	}

	t.Run("a stopped database has no pods, and has its data when it starts", func(t *testing.T) {
		if out, err := sql(t, name, "create table t (id int); insert into t values (1)"); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		endpoints := db.Status.Endpoints
		set(t, v1alpha1.StateStopped)
		within(t, 3*time.Minute, "every pod to be gone", func() string {
			// The poolers too. They would hold on to the quota.
			out := must(t, "get", "pods", "-l", "cnpg.io/cluster="+name, "-o", "name")
			if err := c.Get(t.Context(), key, db); err != nil || db.Status.Phase != v1alpha1.PhaseStopped {
				return "it is " + string(db.Status.Phase)
			}
			return out
		})
		if out := must(t, "get", "pvc", "-l", "cnpg.io/cluster="+name, "-o", "name"); out == "" {
			t.Error("its storage is gone")
		}
		set(t, v1alpha1.StateRunning)
		db = waitReady(t, c, name)
		if out, err := sql(t, name, "select count(*) from t"); err != nil || out != "1" {
			t.Errorf("after the start: %q, %v", out, err)
		}
		if endpoints != nil && (db.Status.Endpoints == nil || db.Status.Endpoints.Pooled != endpoints.Pooled) {
			t.Errorf("the endpoints were %+v, and are %+v", endpoints, db.Status.Endpoints)
		}
	})

	t.Run("a delete leaves backups with the last change", func(t *testing.T) {
		if out, err := sql(t, name, "insert into t values (2)"); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		last := must(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "-qAt", "-c", "select pg_walfile_name(pg_current_wal_lsn())")
		if err := c.Delete(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		within(t, 5*time.Minute, "the database to be gone", func() string {
			if err := c.Get(t.Context(), key, db); !apierrors.IsNotFound(err) {
				return "it is " + string(db.Status.Phase)
			}
			return ""
		})
		within(t, 2*time.Minute, "its pods, storage and Secrets to be gone", func() string {
			out, _ := kubectl(t, "get", "clusters.postgresql.cnpg.io,poolers.postgresql.cnpg.io,pods,pvc,secrets", "-o", "name")
			return strings.Join(slices.DeleteFunc(strings.Split(out, "\n"), func(line string) bool { return !strings.Contains(line, "/"+name) }), ", ")
		})
		logs, err := contents.List(t.Context(), path+"/wals/")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(logs, func(o objectstore.Object) bool { return strings.Contains(o.Key, "/"+last) }) {
			t.Errorf("the log %s with the last change is not in the store: %v", last, logs)
		}
		if taken, err := contents.Folders(t.Context(), path+"/base/"); err != nil || len(taken) == 0 {
			t.Errorf("no base backup is left: %v", err)
		}
	})

	var d v1alpha1.DeletedDatabase
	t.Run("its name is taken until the backups expire", func(t *testing.T) {
		if err := c.Get(t.Context(), key, &d); err != nil {
			t.Fatal(err)
		}
		if days := d.Spec.ExpiresAt.Sub(d.Spec.DeletedAt.Time).Hours() / 24; days < 6.9 || days > 7.1 || d.Spec.LatestPoint == nil || d.Spec.EarliestPoint == nil || d.Spec.Path != path {
			t.Errorf("what is known of it: %+v", d.Spec)
		}
		// Expired early, by removing what keeps it.
		if err := c.Delete(t.Context(), &d); err != nil {
			t.Fatal(err)
		}
		within(t, time.Minute, "its backups to expire", func() string {
			if err := c.Get(t.Context(), key, &d); !apierrors.IsNotFound(err) {
				return "they are still kept"
			}
			return ""
		})
		if left, err := contents.List(t.Context(), path+"/"); err != nil || len(left) > 0 {
			t.Errorf("the store still has %d objects, %v", len(left), err)
		}
	})
}
