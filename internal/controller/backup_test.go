package controller_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/kubetest"
	"github.com/splittingatom/isotope/internal/objectstore"
)

func TestBackups(t *testing.T) {
	cluster := kubetest.StartCluster(t)
	c := cluster.Client
	if err := cnpgv1.AddToScheme(c.Scheme()); err != nil {
		t.Fatal(err)
	}
	startController(t, cluster.AsController(t), nil)
	quotaCounting(t, c)
	waitForPresets(t, c)
	get := func(t *testing.T, name string, object client.Object) {
		t.Helper()
		eventually(t, name, func() string {
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: "iso-apps", Name: name}, object); err != nil {
				return err.Error()
			}
			return ""
		})
	}

	t.Run("a store that does not work is not registered, and nothing of it is kept", func(t *testing.T) {
		for name, test := range map[string]struct {
			keys   objectstore.Keys
			bucket string
			want   string
		}{
			"wrong keys": {objectstore.Keys{AccessKeyID: "good", SecretAccessKey: "wr0ng-secret"}, "backups", "does not accept these keys"},
			"no bucket":  {goodKeys, "gone", "no such bucket"},
			"no keys":    {objectstore.Keys{}, "backups", "needs an access key id"},
		} {
			_, err := objectstore.Register(t.Context(), c, memory.Open, "isotope-system", "bad", v1alpha1.ObjectStoreSpec{Bucket: test.bucket}, test.keys)
			if err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "wr0ng") {
				t.Errorf("%s: got %v, want %q", name, err, test.want)
			}
		}
		if err := c.Get(t.Context(), client.ObjectKey{Name: "bad"}, &v1alpha1.ObjectStore{}); !apierrors.IsNotFound(err) {
			t.Errorf("the store: %v", err)
		}
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: "isotope-system", Name: objectstore.SecretName("bad")}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
			t.Errorf("its keys: %v", err)
		}
	})

	workingStore(t, c)
	if err := c.Create(t.Context(), &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "apps"}, Spec: v1alpha1.ProjectSpec{ObjectStore: "main"}}); err != nil {
		t.Fatal(err)
	}
	var keys corev1.Secret
	get(t, "isotope-object-store", &keys)
	if string(keys.Data[objectstore.SecretAccess]) != "good" {
		t.Error("the project did not get the keys of its store")
	}

	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "notes"},
		Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: *amount("1Gi"), Backup: v1alpha1.BackupPolicy{RetentionDays: 14}, Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	if err := c.Create(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	server := "notes-" + string(db.UID)[:8]
	path := "apps/" + server

	t.Run("every database archives its logs and is backed up daily", func(t *testing.T) {
		var running cnpgv1.Cluster
		get(t, "notes", &running)
		if len(running.Spec.Plugins) != 1 || running.Spec.Plugins[0].IsWALArchiver == nil || !*running.Spec.Plugins[0].IsWALArchiver || running.Spec.Plugins[0].Parameters["serverName"] != server {
			t.Errorf("plugins %+v", running.Spec.Plugins)
		}
		var schedule cnpgv1.ScheduledBackup
		get(t, "notes", &schedule)
		if s := schedule.Spec; !strings.HasSuffix(s.Schedule, " * * *") || s.Immediate == nil || !*s.Immediate || s.Suspend != nil && *s.Suspend {
			t.Errorf("schedule %+v", s)
		}
		archive := &unstructured.Unstructured{}
		archive.SetGroupVersionKind(schema.GroupVersionKind{Group: "barmancloud.cnpg.io", Version: "v1", Kind: "ObjectStore"})
		get(t, "notes", archive)
		days, _, _ := unstructured.NestedString(archive.Object, "spec", "retentionPolicy")
		to, _, _ := unstructured.NestedString(archive.Object, "spec", "configuration", "destinationPath")
		if days != "14d" || to != "s3://backups/apps/" {
			t.Errorf("kept %q, in %q", days, to)
		}
	})

	store := memory.Open(v1alpha1.ObjectStoreSpec{Bucket: "backups"}, goodKeys)
	put := func(t *testing.T, key string) {
		t.Helper()
		if err := store.Put(t.Context(), key, []byte("12345")); err != nil {
			t.Fatal(err)
		}
	}
	has := func(key string) bool { _, err := store.Get(t.Context(), key); return err == nil }
	take := func(t *testing.T, name, id string) *v1alpha1.Backup {
		t.Helper()
		b := &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: name}, Spec: v1alpha1.BackupSpec{Database: "notes"}}
		if err := c.Create(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		finish(t, c, client.ObjectKeyFromObject(db)) // A backup waits for the database.
		var taken cnpgv1.Backup
		get(t, "named."+name, &taken)
		put(t, path+"/base/"+id+"/data.tar.gz")
		put(t, path+"/base/"+id+"/backup.info")
		now := metav1.Now()
		taken.Status.Phase, taken.Status.BackupID, taken.Status.StoppedAt = cnpgv1.BackupPhaseCompleted, id, &now
		if err := c.Status().Update(t.Context(), &taken); err != nil {
			t.Fatal(err)
		}
		eventually(t, "backup "+name, func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(b), b); err != nil || b.Status.Phase != v1alpha1.PhaseReady {
				return string(b.Status.Phase) + " is not ready"
			}
			return ""
		})
		return b
	}
	remove := func(t *testing.T, object client.Object) {
		t.Helper()
		if err := c.Delete(t.Context(), object); err != nil {
			t.Fatal(err)
		}
		eventually(t, object.GetName()+" to be gone", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(object), object); !apierrors.IsNotFound(err) {
				return "it is still there"
			}
			return ""
		})
	}
	put(t, path+"/wals/0000000100000000/000000010000000000000001.gz")
	launch := take(t, "before-launch", "20270101T000000")
	kept := func(id string) string { return path + "/base/" + id + "/annotations/keep" }

	t.Run("a named backup is exempt from retention until it is deleted", func(t *testing.T) {
		if s := launch.Status; s.Path != path || s.ID != "20270101T000000" || s.Size.Value() != 10 || s.CompletedAt == nil || s.Engine != v1alpha1.EnginePostgres {
			t.Errorf("status %+v", s)
		}
		// Barman takes anything but this exact word to mean that all later logs are needed too.
		if marker, err := store.Get(t.Context(), kept("20270101T000000")); err != nil || string(marker) != "standalone" {
			t.Errorf("the marker is %q, %v", marker, err)
		}
		remove(t, launch)
		if has(kept("20270101T000000")) {
			t.Error("the marker is still there")
		}
		if !has(path + "/base/20270101T000000/backup.info") {
			t.Error("a backup that the retention period may still need was removed")
		}
	})

	t.Run("a database says what it can be restored to", func(t *testing.T) {
		for name, completed := range map[string]time.Duration{"notes-1": -time.Minute, "notes-2": -time.Second} {
			b := &cnpgv1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: name}, Spec: cnpgv1.BackupSpec{Cluster: cnpgv1.LocalObjectReference{Name: "notes"}, Method: cnpgv1.BackupMethodPlugin}}
			if err := c.Create(t.Context(), b); err != nil {
				t.Fatal(err)
			}
			at := metav1.NewTime(time.Now().Add(completed))
			b.Status.Phase, b.Status.StoppedAt = cnpgv1.BackupPhaseCompleted, &at
			if err := c.Status().Update(t.Context(), b); err != nil {
				t.Fatal(err)
			}
		}
		put(t, path+"/wals/0000000100000000/000000010000000000000002.00000028.backup.gz")
		put(t, path+"/wals/0000000200000000/000000020000000000000003.gz")
		put(t, path+"/wals/00000002.history.gz")
		pretendRunning(t, c, "notes")
		eventually(t, "the recovery status", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), db); err != nil {
				t.Fatal(err)
			}
			r := db.Status.Recovery
			if r == nil {
				return "there is none: " + string(db.Status.Phase)
			}
			if r.LastArchivedPosition != "000000020000000000000003" || r.LatestPoint == nil || r.EarliestPoint == nil || r.LastBackupAt == nil ||
				r.LastBackupAt.Sub(r.EarliestPoint.Time) < 58*time.Second {
				return fmt.Sprintf("%+v", *r)
			}
			return ""
		})
	})

	t.Run("a backup of a database that is gone is removed from the store", func(t *testing.T) {
		one, two := take(t, "one", "20270102T000000"), take(t, "two", "20270103T000000")
		if err := store.Delete(t.Context(), path+"/base/20270101T000000/backup.info"); err != nil {
			t.Fatal(err)
		}
		if err := store.Delete(t.Context(), path+"/base/20270101T000000/data.tar.gz"); err != nil {
			t.Fatal(err)
		}
		remove(t, db)
		remove(t, one)
		if has(path+"/base/20270102T000000/data.tar.gz") || !has(path+"/base/20270103T000000/data.tar.gz") || !has(kept("20270103T000000")) {
			t.Error("not exactly the deleted backup is gone")
		}
		remove(t, two)
		if left, err := store.List(t.Context(), path); err != nil || len(left) > 0 {
			t.Errorf("after the last backup the store still has %v, %v", left, err)
		}
	})

	t.Run("a backup of nothing fails", func(t *testing.T) {
		b := &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "nothing"}, Spec: v1alpha1.BackupSpec{Database: "gone"}}
		if err := c.Create(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the failure", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(b), b); err != nil || b.Status.Phase != v1alpha1.PhaseFailed {
				return "it is " + string(b.Status.Phase)
			}
			return ""
		})
	})
}

// pretendRunning reports what the operator does of a database that runs. There are no pods here.
func pretendRunning(t *testing.T, c client.Client, name string) {
	t.Helper()
	key := client.ObjectKey{Namespace: "iso-apps", Name: name}
	var running cnpgv1.Cluster
	var logical cnpgv1.Database
	eventually(t, "the cluster and database of "+name, func() string {
		if err := c.Get(t.Context(), key, &running); err != nil {
			return err.Error()
		}
		if err := c.Get(t.Context(), key, &logical); err != nil {
			return err.Error()
		}
		return ""
	})
	running.Status.Phase, running.Status.ReadyInstances = cnpgv1.PhaseHealthy, 1
	applied := true
	logical.Status.Applied, logical.Status.ObservedGeneration = &applied, logical.Generation
	labels := map[string]string{"cnpg.io/poolerName": name + "-pooled"}
	pooler := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: name + "-pooled"}, Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels},
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pgbouncer", Image: "example.com/pgbouncer"}}}}}}
	if err := c.Create(t.Context(), pooler); err != nil {
		t.Fatal(err)
	}
	pooler.Status.Replicas, pooler.Status.ReadyReplicas = 1, 1
	for _, object := range []client.Object{&running, &logical, pooler} {
		if err := c.Status().Update(t.Context(), object); err != nil {
			t.Fatal(err)
		}
	}
}
