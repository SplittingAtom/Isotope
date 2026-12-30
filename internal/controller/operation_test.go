package controller_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/kubetest"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/pgtest"
)

func TestOperations(t *testing.T) {
	cluster := kubetest.StartWithAdmission(t)
	c := cluster.Client
	if err := cnpgv1.AddToScheme(c.Scheme()); err != nil {
		t.Fatal(err)
	}
	records, err := history.Open(t.Context(), pgtest.Start(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(records.Close)
	startController(t, cluster.AsController(t), webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir}),
		func(o *controller.Options) { o.History, o.AuditDays, o.OperationsDays = records, 730, 365 })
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
	get := func(t *testing.T) *v1alpha1.Database {
		t.Helper()
		var db v1alpha1.Database
		if err := c.Get(t.Context(), key, &db); err != nil {
			t.Fatal(err)
		}
		return &db
	}
	change := func(t *testing.T, change func(*v1alpha1.Database)) error {
		t.Helper()
		db := get(t)
		before := db.DeepCopy()
		change(db)
		return c.Patch(t.Context(), db, client.MergeFrom(before))
	}
	recorded := func(t *testing.T, name string) (o history.Operation) {
		t.Helper()
		eventually(t, "the record of "+name, func() string {
			var err error
			if o, err = records.Operation(t.Context(), "apps", name); err != nil {
				return err.Error()
			}
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: key.Namespace, Name: name}, &v1alpha1.Operation{}); !apierrors.IsNotFound(err) {
				return fmt.Sprintf("it is still in Kubernetes: %v", err)
			}
			return ""
		})
		return o
	}
	ada := v1alpha1.Requester{Kind: "person", ID: "ada", Name: "Ada", Agent: "helper"}

	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
		Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: *amount("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	operation.StampNew(db, v1alpha1.OperationCreate, ada)
	if err := c.Create(t.Context(), db); err != nil {
		t.Fatal(err)
	}

	backup := &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: "early"}, Spec: v1alpha1.BackupSpec{Database: key.Name}}
	t.Run("while one runs, a change is refused and a backup waits", func(t *testing.T) {
		eventually(t, "the operation", func() string {
			if last := get(t).Status.LastOperation; last == nil || last.Phase != v1alpha1.OperationRunning {
				return fmt.Sprintf("%+v", last)
			}
			return ""
		})
		err := change(t, func(db *v1alpha1.Database) { db.Spec.ReadReplicas = 1 })
		if !apierrors.IsConflict(err) || !strings.Contains(err.Error(), `the operation "create" of the database "notes" is still running, and only one runs at a time`) {
			t.Errorf("got %v", err)
		}
		if err := change(t, func(db *v1alpha1.Database) { db.Labels = map[string]string{"team": "shop"} }); err != nil {
			t.Errorf("a label is not an operation: %v", err)
		}
		if err := c.Create(t.Context(), backup); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the backup to wait", func() string {
			_ = c.Get(t.Context(), client.ObjectKeyFromObject(backup), backup)
			if last := backup.Status.LastOperation; last == nil || last.Phase != v1alpha1.OperationPending || !strings.Contains(last.Message, "has finished") {
				return fmt.Sprintf("%+v", last)
			}
			return ""
		})
	})

	t.Run("a finished one is in the history, with who asked and through which agent", func(t *testing.T) {
		pretendRunning(t, c, key.Name)
		o := recorded(t, operation.Change(db, 1))
		if o.Type != v1alpha1.OperationCreate || o.Phase != v1alpha1.OperationSucceeded || o.Requester != ada || o.Database != "notes" || len(o.Steps) == 0 || o.StartedAt == nil || o.Finish == nil {
			t.Errorf("got %+v", o)
		}
		if last := get(t).Status.LastOperation; last == nil || last.Name != o.Name || last.Phase != v1alpha1.OperationSucceeded {
			t.Errorf("the database says %+v", last)
		}
	})

	t.Run("a backup starts when it can, and keeps changes out", func(t *testing.T) {
		eventually(t, "the backup to start", func() string {
			_ = c.Get(t.Context(), client.ObjectKeyFromObject(backup), backup)
			if last := backup.Status.LastOperation; last == nil || last.Phase != v1alpha1.OperationRunning {
				return fmt.Sprintf("%+v", last)
			}
			return ""
		})
		if err := change(t, func(db *v1alpha1.Database) { db.Spec.ReadReplicas = 1 }); !apierrors.IsConflict(err) || !strings.Contains(err.Error(), `the backup "early" of the database "notes" is still running`) {
			t.Errorf("got %v", err)
		}
		if err := c.Delete(t.Context(), backup); err != nil {
			t.Fatal(err)
		}
		if o := recorded(t, operation.Name(backup, operation.Backup)); o.Type != v1alpha1.OperationBackup || o.Phase != v1alpha1.OperationFailed || !strings.Contains(o.Message, "deleted before it was complete") {
			t.Errorf("got %+v", o)
		}
	})

	t.Run("a change made in Kubernetes is recorded as that, and not as the last person's", func(t *testing.T) {
		if err := change(t, func(db *v1alpha1.Database) { db.Spec.Backup.RetentionDays = 9 }); err != nil {
			t.Fatal(err)
		}
		o := recorded(t, operation.Change(db, 2))
		if o.Type != v1alpha1.OperationUpdate || o.Requester.Kind != "administrator" || o.Requester.ID != "" || o.Phase != v1alpha1.OperationSucceeded {
			t.Errorf("got %+v", o)
		}
	})

	t.Run("a delete ends what runs, and its records outlast the database", func(t *testing.T) {
		var running cnpgv1.Cluster
		if err := c.Get(t.Context(), key, &running); err != nil {
			t.Fatal(err)
		}
		running.Status.Phase = cnpgv1.PhaseCreatingReplica
		if err := c.Status().Update(t.Context(), &running); err != nil {
			t.Fatal(err)
		}
		if err := change(t, func(db *v1alpha1.Database) {
			db.Spec.ReadReplicas = 1
			operation.Stamp(db, operation.Request{Operation: operation.Change(db, 3), Type: v1alpha1.OperationResize, Requester: ada})
		}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the resize to run", func() string {
			if last := get(t).Status.LastOperation; last.Name != operation.Change(db, 3) || last.Phase != v1alpha1.OperationRunning {
				return fmt.Sprintf("%+v", last)
			}
			return ""
		})
		if err := change(t, func(db *v1alpha1.Database) {
			operation.Stamp(db, operation.Request{Operation: operation.Name(db, operation.Delete), Type: v1alpha1.OperationDelete, Requester: ada})
		}); err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(t.Context(), get(t)); err != nil {
			t.Fatal(err)
		}
		if o := recorded(t, operation.Change(db, 3)); o.Type != v1alpha1.OperationResize || o.Phase != v1alpha1.OperationFailed || !strings.Contains(o.Message, "deleted before this was finished") {
			t.Errorf("got %+v", o)
		}
		if o := recorded(t, operation.Name(db, operation.Delete)); o.Phase != v1alpha1.OperationSucceeded || o.Requester != ada {
			t.Errorf("got %+v", o)
		}
		for name, object := range map[string]client.Object{"the database": &v1alpha1.Database{}, "its cluster": &cnpgv1.Cluster{}} {
			eventually(t, name+" to be gone", func() string {
				if err := c.Get(context.WithoutCancel(t.Context()), key, object); !apierrors.IsNotFound(err) {
					return fmt.Sprint(err)
				}
				return ""
			})
		}
		if all, err := records.Operations(t.Context(), history.Page{Project: "apps", Database: "notes", Limit: 10}); err != nil || len(all) != 5 {
			t.Errorf("%d records of the deleted database, %v; want 5", len(all), err)
		}
	})
}
