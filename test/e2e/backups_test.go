//go:build e2e

package e2e

import (
	"fmt"
	"regexp"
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

func backups(t *testing.T, c client.Client) {
	t.Run("a store with wrong keys is not registered", func(t *testing.T) {
		wrong := objectstore.Keys{AccessKeyID: storeKeys.AccessKeyID, SecretAccessKey: "wr0ng-secret"}
		_, err := objectstore.Register(t.Context(), c, objectstore.Open, "isotope-system", "wrong", store(), wrong)
		if err == nil || !strings.Contains(err.Error(), "does not accept these keys") || strings.Contains(err.Error(), "wr0ng") {
			t.Errorf("got %v", err)
		}
		elsewhere := store()
		elsewhere.Bucket = "nowhere"
		if _, err := objectstore.Register(t.Context(), c, objectstore.Open, "isotope-system", "wrong", elsewhere, storeKeys); err == nil || !strings.Contains(err.Error(), `no bucket "nowhere"`) {
			t.Errorf("got %v", err)
		}
		if err := c.Get(t.Context(), client.ObjectKey{Name: "wrong"}, &v1alpha1.ObjectStore{}); !apierrors.IsNotFound(err) {
			t.Errorf("the store: %v", err)
		}
		if out := must(t, "-n", "isotope-system", "get", "secrets", "-o", "name"); strings.Contains(out, "wrong") {
			t.Errorf("the keys were kept: %s", out)
		}
	})

	const name = "kept"
	removeAfter(t, c, name)
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.DatabaseSpec{
		Preset: "tiny", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	if err := c.Create(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	waitReady(t, c, name)
	contents := objectstore.Open(store(), storeKeys)
	path := objectstore.Path(store().Prefix, project, name+"-"+string(db.UID)[:8]+"-"+db.Spec.Postgres.Version)
	inStore := func(t *testing.T) []string {
		t.Helper()
		ids, err := contents.Folders(t.Context(), path+"/base/")
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}

	t.Run("a new database is backed up without being asked", func(t *testing.T) {
		if _, err := sql(t, name, "create table t (id int)"); err != nil {
			t.Fatal(err)
		}
		must(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "-qAt", "-c", "select pg_switch_wal()")
		within(t, 4*time.Minute, "its recovery status", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), db); err != nil {
				return err.Error()
			}
			r := db.Status.Recovery
			if r == nil || r.EarliestPoint == nil || r.LatestPoint == nil || r.LastBackupAt == nil || r.LastArchivedPosition == "" || r.LatestPoint.Before(r.EarliestPoint) {
				return fmt.Sprintf("%+v", r)
			}
			return ""
		})
		if ids := inStore(t); len(ids) != 1 {
			t.Errorf("the store has the backups %v", ids)
		}
	})
	first := inStore(t)[0]

	b := &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "before-launch"}, Spec: v1alpha1.BackupSpec{Database: name}}
	if err := c.Create(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	within(t, 3*time.Minute, "the named backup", func() string {
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(b), b); err != nil {
			return err.Error()
		}
		return isReady(&b.Status.Status, b.Generation)
	})
	if b.Status.Path != path || b.Status.Size.Value() < 1<<20 || b.Status.CompletedAt == nil {
		t.Errorf("status %+v", b.Status)
	}

	// Two more, so that neither of the first two is what the window starts from. They are taken
	// as named ones and given up at once, which makes them ordinary.
	ordinary := func(name string) string {
		t.Helper()
		b := &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.BackupSpec{Database: db.Name}}
		if err := c.Create(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		within(t, 3*time.Minute, "backup "+name, func() string {
			_ = c.Get(t.Context(), client.ObjectKeyFromObject(b), b)
			return isReady(&b.Status.Status, b.Generation)
		})
		if err := c.Delete(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		within(t, time.Minute, "backup "+name+" to be given up", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(b), b); !apierrors.IsNotFound(err) {
				return "it is still there"
			}
			return ""
		})
		return b.Status.ID
	}
	old, fresh := ordinary("old"), ordinary("fresh")
	// Barman reads the age of a backup from here, in the order in which they were taken.
	date := regexp.MustCompile(`(?m)^(begin_time|end_time)=\d{4}-\d\d-\d\d`)
	for id, days := range map[string]int{first: 11, b.Status.ID: 10, old: 9} {
		key := path + "/base/" + id + "/backup.info"
		info, err := contents.Get(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		aged := date.ReplaceAll(info, []byte("${1}="+time.Now().AddDate(0, 0, -days).Format(time.DateOnly)))
		if string(aged) == string(info) {
			t.Fatal("backup.info has no dates to change")
		}
		if err := contents.Put(t.Context(), key, aged); err != nil {
			t.Fatal(err)
		}
	}
	// Retention is applied when the pod starts, and every 30 minutes after that.
	expire := func(t *testing.T, id string) {
		t.Helper()
		waitReady(t, c, name)
		must(t, "delete", "pod", primary(t, name))
		within(t, 3*time.Minute, "backup "+id+" to leave the store", func() string {
			if slices.Contains(inStore(t), id) {
				return "it is still there"
			}
			return ""
		})
	}
	t.Run("a named backup outlasts the retention period", func(t *testing.T) {
		expire(t, first)
		if ids := inStore(t); !slices.Contains(ids, b.Status.ID) || !slices.Contains(ids, old) || !slices.Contains(ids, fresh) {
			t.Errorf("the store has %v; want %s, %s and %s", ids, b.Status.ID, old, fresh)
		}
	})
	t.Run("and goes after it is deleted", func(t *testing.T) {
		if err := c.Delete(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		within(t, time.Minute, "the backup to be gone", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(b), b); !apierrors.IsNotFound(err) {
				return "it is still there"
			}
			return ""
		})
		expire(t, b.Status.ID)
	})

	t.Run("the keys of the store are nowhere to be read", func(t *testing.T) {
		waitReady(t, c, name)
		pod := primary(t, name)
		places := map[string]string{"the controller's log": logged.String()}
		read := func(what string, args ...string) { places[what] = must(t, args...) }
		read("the pod's logs", "logs", pod, "--all-containers", "--tail=-1")
		read("the operator's log", "-n", "cnpg-system", "logs", "deploy/cnpg-controller-manager", "--tail=-1")
		read("the plugin's log", "-n", "cnpg-system", "logs", "deploy/barman-cloud", "--tail=-1")
		read("events", "get", "events", "-A", "-o", "json")
		read("Isotope's resources", "get", "isotope", "-A", "-o", "json")
		read("the operator's resources", "get", "clusters.postgresql.cnpg.io,backups.postgresql.cnpg.io,scheduledbackups.postgresql.cnpg.io,objectstores.barmancloud.cnpg.io,pods", "-o", "json")
		for place, text := range places {
			if len(text) < 100 {
				t.Errorf("%s: only %q was read", place, text)
			}
			for _, secret := range []string{storeKeys.SecretAccessKey, storeKeys.AccessKeyID, "wr0ng-secret"} {
				if strings.Contains(text, secret) {
					t.Errorf("%s holds a key", place)
				}
			}
		}
	})
}
