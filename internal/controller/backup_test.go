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
	"k8s.io/apimachinery/pkg/api/meta"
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
	server := "notes-" + string(db.UID)[:8] + "-18" // Each major version has a folder of its own.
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

	t.Run("backups that fail are told, and those that wait for the log", func(t *testing.T) {
		said := func(want string) {
			t.Helper()
			var last time.Time
			eventually(t, "the condition "+want, func() string {
				if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), db); err != nil {
					t.Fatal(err)
				}
				work := meta.FindStatusCondition(db.Status.Conditions, v1alpha1.ConditionBackups)
				if work == nil || work.Reason != want || (work.Status == metav1.ConditionTrue) != (want == "Working") {
					// Isotope looks once a minute, and whenever something of the database changes. Not at
					// every look here: what a slow machine finds out would always be about an older one.
					if time.Since(last) > 2*time.Second {
						last = time.Now()
						touched := db.DeepCopy()
						metav1.SetMetaDataAnnotation(&touched.ObjectMeta, "example.com/touched", last.String())
						_ = c.Patch(t.Context(), touched, client.MergeFrom(db))
					}
					return fmt.Sprintf("%+v", work)
				}
				if strings.Contains(work.Message, "s3cret") {
					t.Errorf("it repeats what the tools said: %s", work.Message)
				}
				return ""
			})
		}
		archiving := func(status metav1.ConditionStatus, since time.Duration) {
			t.Helper()
			eventually(t, "the state of the log", func() string {
				var running cnpgv1.Cluster
				if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), &running); err != nil {
					return err.Error()
				}
				meta.RemoveStatusCondition(&running.Status.Conditions, string(cnpgv1.ConditionContinuousArchiving))
				meta.SetStatusCondition(&running.Status.Conditions, metav1.Condition{Type: string(cnpgv1.ConditionContinuousArchiving), Status: status,
					Reason: "Test", Message: "barman said s3cret", LastTransitionTime: metav1.NewTime(time.Now().Add(-since))})
				if err := c.Status().Update(t.Context(), &running); err != nil {
					return err.Error()
				}
				return ""
			})
		}
		said("Working")
		archiving(metav1.ConditionFalse, 5*time.Minute)
		said("ArchiveFailing")
		waiting := &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: db.Namespace, Name: "waiting"}, Spec: v1alpha1.BackupSpec{Database: db.Name}}
		if err := c.Create(t.Context(), waiting); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the backup that waits", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(waiting), waiting); err != nil {
				return err.Error()
			}
			if waiting.Status.Phase != v1alpha1.PhasePending || !strings.Contains(message(waiting.Status.Conditions), "the object store does not take") {
				return string(waiting.Status.Phase) + ": " + message(waiting.Status.Conditions)
			}
			return ""
		})
		archiving(metav1.ConditionTrue, 0)
		said("Working")
		var taken cnpgv1.Backup
		get(t, "named.waiting", &taken)
		taken.Status.Phase, taken.Status.Error = cnpgv1.BackupPhaseFailed, "barman said s3cret"
		if err := c.Status().Update(t.Context(), &taken); err != nil {
			t.Fatal(err)
		}
		said("BackupFailed")
		remove(t, waiting)
		remove(t, &taken) // Kubernetes does this, as it belongs to the other. No part of that runs here.
		said("Working")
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

	t.Run("a deleted database can be restored until its backups expire", func(t *testing.T) {
		const name = "past"
		db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: name},
			Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: *amount("1Gi"), Backup: v1alpha1.BackupPolicy{RetentionDays: 14}, Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
		if err := c.Create(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		folder := "apps/" + name + "-" + string(db.UID)[:8] + "-18"
		var running cnpgv1.Cluster
		get(t, name, &running)
		running.Status.CurrentPrimary = name + "-1"
		if err := c.Status().Update(t.Context(), &running); err != nil {
			t.Fatal(err)
		}
		put(t, folder+"/wals/0000000100000000/000000010000000000000001.gz")
		if err := c.Delete(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		says := func(want string) {
			t.Helper()
			eventually(t, want, func() string {
				if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), db); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(message(db.Status.Conditions), want) {
					return "it says: " + message(db.Status.Conditions)
				}
				return ""
			})
		}
		says("first backup is not complete yet")
		get(t, name, &running)
		running.Status.ReadyInstances = 1
		if err := c.Status().Update(t.Context(), &running); err != nil {
			t.Fatal(err)
		}
		// The schedule made none here, as when its first one failed.
		get(t, name+"-first-1", &cnpgv1.Backup{})

		b := &cnpgv1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: name + "-daily"}, Spec: cnpgv1.BackupSpec{Cluster: cnpgv1.LocalObjectReference{Name: name}, Method: cnpgv1.BackupMethodPlugin}}
		if err := c.Create(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		put(t, folder+"/base/20270105T000000/data.tar.gz")
		now := metav1.Now()
		b.Status.Phase, b.Status.StoppedAt = cnpgv1.BackupPhaseCompleted, &now
		if err := c.Status().Update(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		says("is being stopped")
		get(t, name, &running)
		if running.Annotations["cnpg.io/hibernation"] != "on" || !running.DeletionTimestamp.IsZero() {
			t.Errorf("the cluster is not being stopped, or is gone too early: %v", running.Annotations)
		}
		running.Status.Conditions = []metav1.Condition{{Type: "cnpg.io/hibernation", Status: metav1.ConditionTrue, Reason: "Hibernated", LastTransitionTime: now}}
		if err := c.Status().Update(t.Context(), &running); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the database to be gone", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), db); !apierrors.IsNotFound(err) {
				return "it is still there: " + message(db.Status.Conditions)
			}
			return ""
		})
		var d v1alpha1.DeletedDatabase
		get(t, name, &d)
		if s := d.Spec; s.UID != db.UID || s.Path != folder || s.ExpiresAt.Sub(s.DeletedAt.Time).Round(24*time.Hour) != 14*24*time.Hour || s.LatestPoint == nil || s.EarliestPoint == nil || s.Database.Preset != "small" {
			t.Errorf("what is known of it: %+v", s)
		}
		if !has(folder + "/base/20270105T000000/data.tar.gz") {
			t.Error("its backups are gone")
		}
		remove(t, &d)
		if left, err := store.List(t.Context(), folder); err != nil || len(left) > 0 {
			t.Errorf("after they expired the store still has %v, %v", left, err)
		}
	})

	t.Run("backups expire at their time, except named ones", func(t *testing.T) {
		expired := func(name, folder string) *v1alpha1.DeletedDatabase {
			return &v1alpha1.DeletedDatabase{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: name, Finalizers: []string{"isotope.splittingatom.io/backups"}},
				Spec: v1alpha1.DeletedDatabaseSpec{UID: "12345678-0000", Database: db.Spec, Version: "18.4", Path: folder, DeletedAt: metav1.NewTime(time.Now().Add(-time.Hour)), ExpiresAt: metav1.Now()}}
		}
		folder := "apps/older-12345678-18"
		for _, key := range []string{"/base/1/data.tar.gz", "/base/2/data.tar.gz", "/base/2/annotations/keep", "/wals/0000000100000000/000000010000000000000001.gz"} {
			put(t, folder+key)
		}
		named := &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "of-older"}, Spec: v1alpha1.BackupSpec{Database: "older"}}
		if err := c.Create(t.Context(), named); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the named backup to be recorded", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(named), named); err != nil {
				return err.Error()
			}
			named.Status.Phase, named.Status.Path, named.Status.ID, named.Status.Engine = v1alpha1.PhaseReady, folder, "2", v1alpha1.EnginePostgres
			if err := c.Status().Update(t.Context(), named); err != nil {
				return err.Error()
			}
			return ""
		})
		if err := c.Create(t.Context(), expired("older", folder)); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the ordinary backup to go", func() string {
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: "iso-apps", Name: "older"}, &v1alpha1.DeletedDatabase{}); !apierrors.IsNotFound(err) {
				return "the deleted database is still known"
			}
			return ""
		})
		if has(folder+"/base/1/data.tar.gz") || !has(folder+"/base/2/data.tar.gz") || !has(folder+"/wals/0000000100000000/000000010000000000000001.gz") {
			t.Error("not exactly the ordinary backup is gone")
		}

		put(t, "apps/another-87654321/base/1/data.tar.gz")
		wrong := expired("stray", "apps/another-87654321")
		if err := c.Create(t.Context(), wrong); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the refusal", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(wrong), wrong); err != nil || !strings.Contains(message(wrong.Status.Conditions), "is not that of the database") {
				return fmt.Sprint(err, message(wrong.Status.Conditions))
			}
			return ""
		})
		if !has("apps/another-87654321/base/1/data.tar.gz") {
			t.Error("the backups of another database are gone")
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

func message(conditions []metav1.Condition) string {
	if c := meta.FindStatusCondition(conditions, "Ready"); c != nil {
		return c.Message
	}
	return ""
}
