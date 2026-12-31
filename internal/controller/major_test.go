package controller_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/kubetest"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/pgtest"
)

// The test is the operator here: it says what CloudNativePG would. The end-to-end test has the
// real one.
func TestMajorUpgrades(t *testing.T) {
	cluster := kubetest.StartWithAdmission(t)
	c := cluster.Client
	if err := cnpgv1.AddToScheme(c.Scheme()); err != nil {
		t.Fatal(err)
	}
	server := pgtest.StartOperator(t)
	const refusal = `{"logger":"pg_upgrade","msg":"Checking cluster versions                    ok"}
{"logger":"pg_upgrade","msg":"Checking database connection settings        fatal"}
{"logger":"pg_upgrade","msg":"All non-template0 databases must allow connections."}
{"logger":"pg_upgrade","msg":"Failure, exiting"}`
	logs := func(context.Context, string, string, *corev1.PodLogOptions) (string, error) { return refusal, nil }
	startController(t, cluster.AsController(t), webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir}),
		func(o *controller.Options) {
			o.Engines = engine.NewSet(postgres.New(postgres.WithConnection(server.Open), postgres.WithLogs(logs)))
		})
	quotaCounting(t, c)
	waitForPresets(t, c)
	workingStore(t, c)
	p := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "apps"}, Spec: v1alpha1.ProjectSpec{ObjectStore: "main"}}
	if err := c.Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the project", func() string {
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil || p.Status.Phase != v1alpha1.PhaseReady {
			return fmt.Sprintf("it is %q", p.Status.Phase)
		}
		return ""
	})
	key := client.ObjectKey{Namespace: "iso-apps", Name: "notes"}
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, Annotations: map[string]string{v1alpha1.AnnotationCreatedBy: "ada"}},
		Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: *amount("1Gi"), Backup: v1alpha1.BackupPolicy{RetentionDays: 9}, Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	if err := c.Create(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	pretendRunning(t, c, key.Name)
	store := memory.Open(v1alpha1.ObjectStoreSpec{Bucket: "backups"}, goodKeys)
	folder := "apps/notes-" + string(db.UID)[:8]
	archived := func(t *testing.T, major string) {
		t.Helper()
		if err := store.Put(t.Context(), folder+"-"+major+"/wals/0000000100000000/000000010000000000000001.gz", []byte("12345")); err != nil {
			t.Fatal(err)
		}
	}
	archived(t, "18")

	get := func(t *testing.T) *v1alpha1.Database {
		t.Helper()
		var db v1alpha1.Database
		if err := c.Get(t.Context(), key, &db); err != nil {
			t.Fatal(err)
		}
		return &db
	}
	change := func(change func(*v1alpha1.Database)) error {
		db := get(t)
		before := db.DeepCopy()
		change(db)
		return c.Patch(t.Context(), db, client.MergeFrom(before))
	}
	looks := 0
	// until has the controller look again and again: it does so by itself every few seconds.
	until := func(t *testing.T, what string, check func() string) {
		t.Helper()
		eventually(t, what, func() string {
			if looks++; looks%20 == 1 {
				_ = change(func(db *v1alpha1.Database) {
					metav1.SetMetaDataAnnotation(&db.ObjectMeta, "example.com/look", fmt.Sprint(looks))
				})
			}
			return check()
		})
	}
	running := func(t *testing.T) *cnpgv1.Cluster {
		t.Helper()
		var running cnpgv1.Cluster
		if err := c.Get(t.Context(), key, &running); err != nil {
			t.Fatal(err)
		}
		return &running
	}
	says := func(t *testing.T, change func(*cnpgv1.ClusterStatus)) {
		t.Helper()
		eventually(t, "what the operator says", func() string {
			now := running(t)
			change(&now.Status)
			if err := c.Status().Update(t.Context(), now); err != nil {
				return err.Error()
			}
			return ""
		})
	}
	takeBackup := func(t *testing.T, name string) {
		t.Helper()
		var b cnpgv1.Backup
		until(t, "the backup "+name, func() string {
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: key.Namespace, Name: name}, &b); err != nil {
				last := get(t)
				return fmt.Sprintf("%v; %+v; %s", err, last.Status.LastOperation, message(last.Status.Conditions))
			}
			return ""
		})
		now := metav1.Now()
		b.Status.Phase, b.Status.StoppedAt, b.Status.BackupID = cnpgv1.BackupPhaseCompleted, &now, name
		if err := c.Status().Update(t.Context(), &b); err != nil {
			t.Fatal(err)
		}
	}
	at := func(t *testing.T, what string, major, hibernation string) {
		t.Helper()
		until(t, what, func() string {
			now := running(t)
			if !strings.Contains(now.Spec.ImageName, ":"+major) || now.Spec.Plugins[0].Parameters["serverName"] != strings.TrimPrefix(folder, "apps/")+"-"+major || now.Annotations["cnpg.io/hibernation"] != hibernation {
				return fmt.Sprintf("%s, %+v, %v; %s", now.Spec.ImageName, now.Spec.Plugins[0].Parameters, now.Annotations, message(get(t).Status.Conditions))
			}
			return ""
		})
	}
	image := func(major int) *cnpgv1.ImageInfo {
		return &cnpgv1.ImageInfo{Image: "example.com/postgres", MajorVersion: major}
	}
	hibernated := func(s *cnpgv1.ClusterStatus) {
		s.ReadyInstances = 0
		meta.SetStatusCondition(&s.Conditions, metav1.Condition{Type: "cnpg.io/hibernation", Status: metav1.ConditionTrue, Reason: "Hibernated"})
	}
	served := func(major int) func(*cnpgv1.ClusterStatus) {
		return func(s *cnpgv1.ClusterStatus) {
			s.Phase, s.ReadyInstances, s.PGDataImageInfo = cnpgv1.PhaseHealthy, 1, image(major)
			meta.RemoveStatusCondition(&s.Conditions, "cnpg.io/hibernation")
		}
	}
	says(t, served(18))
	takeBackup(t, "notes-first-1")
	ready := func(t *testing.T, version string) {
		t.Helper()
		until(t, "the database to run "+version, func() string {
			db := get(t)
			if db.Status.Phase != v1alpha1.PhaseReady || !strings.HasPrefix(db.Status.Version, version+".") || db.Spec.Postgres.Version != version || operation.Busy(db, time.Now()) != "" {
				return fmt.Sprintf("%s, %s, %+v; %s", db.Status.Phase, db.Status.Version, db.Status.LastOperation, message(db.Status.Conditions))
			}
			return ""
		})
	}
	ready(t, "18")

	t.Run("only to a later version that is published, by itself", func(t *testing.T) {
		for want, test := range map[string]func(*v1alpha1.Database){
			"an upgrade goes to a later version": func(db *v1alpha1.Database) { db.Spec.Postgres.Version = "17" },
			"Postgres 20 is not published":       func(db *v1alpha1.Database) { db.Spec.Postgres.Version = "20" },
			"is a change of its own": func(db *v1alpha1.Database) {
				db.Spec.Postgres.Version, db.Spec.Storage = "19", *amount("2Gi")
			},
		} {
			if err := change(test); !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), want) {
				t.Errorf("got %v, want %q", err, want)
			}
		}
	})

	t.Run("a check changes nothing, and says what stands in the way", func(t *testing.T) {
		look := func(t *testing.T, name string) *v1alpha1.UpgradeCheck {
			t.Helper()
			u := &v1alpha1.UpgradeCheck{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: name}, Spec: v1alpha1.UpgradeCheckSpec{Database: key.Name, Version: "19"}}
			if err := c.Create(t.Context(), u); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the check", func() string {
				if err := c.Get(t.Context(), client.ObjectKeyFromObject(u), u); err != nil || u.Status.CheckedAt == nil {
					return fmt.Sprintf("%v, %+v", err, u.Status)
				}
				return ""
			})
			return u
		}
		before := get(t).Generation
		if u := look(t, "clear"); u.Status.Phase != v1alpha1.PhaseReady || len(u.Status.Blockers) != 0 {
			t.Errorf("it says %+v", u.Status)
		}
		conn, err := server.As(t.Context(), key.Name, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(context.WithoutCancel(t.Context())) }()
		if _, err := conn.Exec(t.Context(), "CREATE TABLE calls (what regproc)"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second) // Which is the later one, Kubernetes knows to the second.
		if u := look(t, "blocked"); u.Status.Phase != v1alpha1.PhaseFailed || len(u.Status.Blockers) != 1 || !strings.Contains(u.Status.Blockers[0], "public.calls.what (regproc)") {
			t.Errorf("it says %+v", u.Status)
		}
		if get(t).Generation != before {
			t.Error("the database was changed")
		}
		eventually(t, "the earlier check to go", func() string {
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: key.Namespace, Name: "clear"}, &v1alpha1.UpgradeCheck{}); !apierrors.IsNotFound(err) {
				return fmt.Sprintf("it is there: %v", err)
			}
			return ""
		})

		// The upgrade looks again by itself, and gives up before it has done anything.
		if err := change(func(db *v1alpha1.Database) { db.Spec.Postgres.Version = "19" }); err != nil {
			t.Fatal(err)
		}
		until(t, "the upgrade to be given up", func() string {
			if u := get(t).Status.MajorUpgrade; u == nil || !strings.Contains(u.Failure, "Nothing was changed") || !strings.Contains(u.Failure, "public.calls.what") {
				return fmt.Sprintf("%+v", u)
			}
			return ""
		})
		ready(t, "18")
		if _, err := conn.Exec(t.Context(), "DROP TABLE calls"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a rehearsal is on a copy, one at a time, and leaves nothing", func(t *testing.T) {
		rehearse := func(name string) *v1alpha1.UpgradeCheck {
			return &v1alpha1.UpgradeCheck{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: name}, Spec: v1alpha1.UpgradeCheckSpec{Database: key.Name, Version: "19", Rehearse: true}}
		}
		u := rehearse("one")
		if err := c.Create(t.Context(), u); err != nil {
			t.Fatal(err)
		}
		if err := c.Create(t.Context(), rehearse("two")); !apierrors.IsConflict(err) || !strings.Contains(err.Error(), "is being rehearsed already") {
			t.Errorf("a second one: %v", err)
		}
		copied := client.ObjectKey{Namespace: key.Namespace, Name: "rehearsal-" + string(u.UID)[:8]}
		var db v1alpha1.Database
		eventually(t, "the copy", func() string {
			if err := c.Get(t.Context(), copied, &db); err != nil {
				var making v1alpha1.Restore
				getErr := c.Get(t.Context(), copied, &making)
				return fmt.Sprintf("%v; the restore: %v, %s", err, getErr, message(making.Status.Conditions))
			}
			if db.Status.LastOperation == nil {
				return "it is there, and nothing was done with it yet"
			}
			return ""
		})
		if db.Annotations[v1alpha1.AnnotationRehearsal] != "one" || db.Spec.Protected() || db.Spec.Backup.RetentionDays != 1 || db.Spec.Postgres.Version != "18" {
			t.Errorf("the copy is %+v", db.Spec)
		}
		if err := store.Put(t.Context(), "apps/"+db.Name+"-"+string(db.UID)[:8]+"-18/base/x/data.tar.gz", []byte("12345")); err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(t.Context(), u); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the copy to be gone, with its backups", func() string {
			left, err := store.List(t.Context(), "apps/"+db.Name)
			if getErr := c.Get(t.Context(), copied, &db); !apierrors.IsNotFound(getErr) || err != nil || len(left) > 0 {
				return fmt.Sprintf("%v, %v, %v; %v, %+v, %s", getErr, left, err, db.DeletionTimestamp, db.Status.LastOperation, message(db.Status.Conditions))
			}
			return ""
		})
		if err := c.Get(t.Context(), copied, &v1alpha1.DeletedDatabase{}); !apierrors.IsNotFound(err) {
			t.Errorf("the copy is kept as a deleted database: %v", err)
		}
	})

	// prepare takes an upgrade to where the operator makes it.
	prepare := func(t *testing.T) {
		t.Helper()
		if err := change(func(db *v1alpha1.Database) { db.Spec.Postgres.Version = "19" }); err != nil {
			t.Fatal(err)
		}
		if err := change(func(db *v1alpha1.Database) { db.Spec.ReadReplicas = 1 }); !apierrors.IsConflict(err) {
			t.Errorf("another change meanwhile: %v", err)
		}
		at(t, "nothing to change before the backup", "18", "off")
		takeBackup(t, fmt.Sprintf("notes-before-19-%d", get(t).Generation))
		at(t, "the database to be stopped", "18", "on")
		says(t, hibernated)
		at(t, "the operator to be told", "19", "off")
		if v := get(t).Status.Version; !strings.HasPrefix(v, "18.") {
			t.Errorf("it says that it runs %s already", v)
		}
	}
	t.Run("one that fails returns to the version before", func(t *testing.T) {
		prepare(t)
		labels := map[string]string{"cnpg.io/cluster": key.Name, "cnpg.io/jobRole": "major-upgrade"}
		template := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "major-upgrade", Image: "example.com/postgres"}}}}
		job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: "notes-1-major-upgrade", Labels: labels}, Spec: batchv1.JobSpec{Template: template}}
		if err := c.Create(t.Context(), job); err != nil {
			t.Fatal(err)
		}
		requests := corev1.ResourceList{corev1.ResourceCPU: *amount("10m"), corev1.ResourceMemory: *amount("10Mi")}
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: "notes-1-major-upgrade-x", Labels: map[string]string{"batch.kubernetes.io/job-name": job.Name}}, Spec: template.Spec}
		pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{Requests: requests, Limits: requests}
		if err := c.Create(t.Context(), pod); err != nil {
			t.Fatal(err)
		}
		job.Status.Failed = 1
		if err := c.Status().Update(t.Context(), job); err != nil {
			t.Fatal(err)
		}
		at(t, "the operator to be told to go back", "18", "off")
		if err := c.Delete(t.Context(), job, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil {
			t.Fatal(err)
		}
		says(t, served(18))
		ready(t, "18")
		u := get(t).Status.MajorUpgrade
		if u == nil || u.To != "19" || u.StoppedAt == nil || !strings.Contains(u.Failure, "Checking database connection settings: All non-template0 databases must allow connections.") {
			t.Errorf("it says %+v", u)
		}
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: key.Namespace, Name: "notes-before-19"}, &v1alpha1.DeletedDatabase{}); !apierrors.IsNotFound(err) {
			t.Errorf("there is a version before: %v", err)
		}
	})

	t.Run("one that succeeds, and the way back", func(t *testing.T) {
		asked := time.Now()
		prepare(t)
		says(t, served(19))
		until(t, "the first backup of the new version to be needed", func() string {
			db := get(t)
			if db.Status.Phase == v1alpha1.PhaseReady {
				t.Fatal("it is done without a base backup")
			}
			if u := db.Status.MajorUpgrade; !strings.HasPrefix(db.Status.Version, "19.") || u == nil || u.ServingAt == nil || u.Failure != "" {
				return fmt.Sprintf("%s, %+v", db.Status.Version, u)
			}
			return ""
		})
		archived(t, "19")
		time.Sleep(time.Second) // So that no moment is in both versions. The outage sees to that otherwise.
		takeBackup(t, "notes-19-first-1")
		ready(t, "19")
		now := get(t)
		if r := now.Status.Recovery; r == nil || r.EarliestPoint == nil || r.EarliestPoint.Before(now.Status.MajorUpgrade.ServingAt) {
			t.Errorf("it can be restored to %+v", r)
		}
		var before v1alpha1.DeletedDatabase
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: key.Namespace, Name: "notes-before-19"}, &before); err != nil {
			t.Fatal(err)
		}
		s := before.Spec
		if s.Name != "notes" || s.UpgradedTo != "19" || s.Database.Postgres.Version != "18" || s.Path != folder+"-18" || s.LatestPoint == nil || s.LatestPoint.Time.Before(asked.Truncate(time.Second)) ||
			before.Annotations[v1alpha1.AnnotationCreatedBy] != "ada" || s.ExpiresAt.Sub(s.DeletedAt.Time) != 9*24*time.Hour {
			t.Errorf("the version before is %+v", before)
		}
		// Asked for the database itself at a time before the upgrade, a restore finds it too.
		r := &v1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: "back"}, Spec: v1alpha1.RestoreSpec{Source: v1alpha1.RestoreSource{Database: "notes", PointInTime: s.LatestPoint}, Target: v1alpha1.RestoreTarget{Name: "back"}}}
		if err := c.Create(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		var back v1alpha1.Database
		eventually(t, "the way back", func() string {
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: key.Namespace, Name: "back"}, &back); err != nil {
				return err.Error()
			}
			return ""
		})
		if o := back.Spec.Origin; back.Spec.Postgres.Version != "18" || o == nil || o.Path != s.Path || o.Database != "notes" {
			t.Errorf("it leads to %+v, from %+v", back.Spec.Postgres, o)
		}
		// When its time is over only its own folder goes.
		if err := c.Delete(t.Context(), &back); err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(t.Context(), &before); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the backups of the version before to go", func() string {
			old, err := store.List(t.Context(), folder+"-18/")
			if err != nil || len(old) > 0 {
				_ = c.Get(t.Context(), client.ObjectKeyFromObject(&before), &before)
				return fmt.Sprintf("%v, %v; %s", old, err, message(before.Status.Conditions))
			}
			return ""
		})
		if kept, err := store.List(t.Context(), folder+"-19/"); err != nil || len(kept) == 0 {
			t.Errorf("the backups of the new version are gone: %v", err)
		}
	})
}
