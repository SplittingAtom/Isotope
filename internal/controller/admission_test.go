package controller_test

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/kubetest"
)

// Every write here is one an administrator makes directly, without Isotope's API.
func TestAdmission(t *testing.T) {
	cluster := kubetest.StartWithAdmission(t)
	c := cluster.Client
	startController(t, cluster.AsController(t), webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir}))
	quotaCounting(t, c)
	waitForPresets(t, c)
	workingStore(t, c)
	broken := &v1alpha1.ObjectStore{ObjectMeta: metav1.ObjectMeta{Name: "broken"}, Spec: v1alpha1.ObjectStoreSpec{Bucket: "backups", CredentialsSecret: "keys"}}
	project := func(name, store string) *v1alpha1.Project {
		return &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.ProjectSpec{ObjectStore: store,
			Quota: v1alpha1.Quota{CPU: amount("4"), Memory: amount("8Gi"), Storage: amount("100Gi"), Databases: number(3)}}}
	}
	for _, o := range []client.Object{broken, project("apps", "main"), project("no-store", ""), project("broken-store", "broken"),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "elsewhere"}}} {
		if err := c.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"apps", "no-store", "broken-store"} {
		eventually(t, "project "+name, func() string {
			var p v1alpha1.Project
			if err := c.Get(t.Context(), client.ObjectKey{Name: name}, &p); err != nil || p.Status.Phase != v1alpha1.PhaseReady {
				return string(p.Status.Phase) + " is not ready"
			}
			return ""
		})
	}
	database := func(name string, change func(*v1alpha1.Database)) *v1alpha1.Database {
		db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: name},
			Spec: v1alpha1.DatabaseSpec{Preset: "medium", Storage: *amount("20Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
		if change != nil {
			change(db)
		}
		return db
	}
	refused := func(t *testing.T, err error, want ...string) {
		t.Helper()
		if err == nil {
			t.Fatalf("it was accepted; want %q", want)
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("got  %v\nwant %q", err, w)
			}
		}
	}
	// One database of 1 CPU, 2Gi and 20Gi on two instances, and one that is stopped.
	pair := database("pair", func(db *v1alpha1.Database) { db.Spec.Shape = v1alpha1.ShapeHighlyAvailable })
	stopped := database("stopped", func(db *v1alpha1.Database) { db.Spec.State, db.Spec.Preset = v1alpha1.StateStopped, "large" })
	for _, db := range []*v1alpha1.Database{pair, stopped} {
		if err := c.Create(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("use is reported, and a stopped database uses storage only", func(t *testing.T) {
		eventually(t, "the project's use", func() string {
			var p v1alpha1.Project
			if err := c.Get(t.Context(), client.ObjectKey{Name: "apps"}, &p); err != nil {
				t.Fatal(err)
			}
			u := p.Status.Used
			if u.CPU == nil || u.CPU.String() != "2" || u.Memory.String() != "4Gi" || u.Storage.String() != "60Gi" || *u.Databases != 2 {
				return u.CPU.String() + " " + u.Memory.String() + " " + u.Storage.String()
			}
			return ""
		})
	})

	t.Run("a new database", func(t *testing.T) {
		for _, test := range []struct {
			name   string
			change func(*v1alpha1.Database)
			want   []string
		}{
			{"too much CPU and memory", func(db *v1alpha1.Database) {
				db.Spec.Preset, db.Spec.Shape = "large", v1alpha1.ShapeHighlyAvailable
				db.Spec.Storage = *amount("1Gi")
			},
				[]string{`project "apps" does not have enough quota left`, "CPU: 4 requested, 2 available of 4", "memory: 8Gi requested, 4Gi available of 8Gi"}},
			{"replicas count", func(db *v1alpha1.Database) { db.Spec.ReadReplicas = 2; db.Spec.Storage = *amount("1Gi") }, []string{"CPU: 3 requested, 2 available of 4"}},
			{"too much storage", func(db *v1alpha1.Database) { db.Spec.Storage = *amount("50Gi") }, []string{"storage: 50Gi requested, 40Gi available of 100Gi"}},
			{"no storage", func(db *v1alpha1.Database) { db.Spec.Storage = *amount("0") }, []string{"more than nothing"}},
			{"growth limit below storage", func(db *v1alpha1.Database) { db.Spec.StorageGrowthLimit = amount("1Gi") }, []string{"less than the storage of 20Gi"}},
			{"kept too long", func(db *v1alpha1.Database) { db.Spec.Backup.RetentionDays = 36 }, []string{"at most 35 days here, and 36 were requested"}},
			{"unknown preset", func(db *v1alpha1.Database) { db.Spec.Preset = "huge" }, []string{`no compute preset "huge"; the presets are: large, medium, small`}},
			{"unknown version", func(db *v1alpha1.Database) { db.Spec.Postgres.Version = "17" }, []string{"the published versions are: 18, 19"}},
			{"unknown extension", func(db *v1alpha1.Database) { db.Spec.Postgres.Extensions = []string{"plperl"} }, []string{"on offer are: amcheck, "}},
			{"parameter not listed", func(db *v1alpha1.Database) { db.Spec.Postgres.Parameters = map[string]string{"fsync": "off"} }, []string{`the parameter "fsync" is locked: replication, backups, TLS and failover depend on it`}},
			{"unlisted parameter", func(db *v1alpha1.Database) {
				db.Spec.Postgres.Parameters = map[string]string{"bgwriter_delay": "1s"}
			}, []string{`"bgwriter_delay" cannot be set; those that can are: autovacuum_analyze_scale_factor, `}},
			{"parameter out of range", func(db *v1alpha1.Database) {
				db.Spec.Postgres.Parameters = map[string]string{"statement_timeout": "2d"}
			}, []string{`"statement_timeout" cannot be "2d"; it takes a duration with its unit, such as "30s", from 0 to 1d`}},
			{"reserved name", func(db *v1alpha1.Database) { db.Name = "postgres" }, []string{"under another name"}},
			{"no object store", func(db *v1alpha1.Database) { db.Namespace = "iso-no-store" }, []string{`project "no-store" has no object store`}},
			{"object store not working", func(db *v1alpha1.Database) { db.Namespace = "iso-broken-store" }, []string{`object store "broken" of project "broken-store" is not working`}},
			{"outside a project", func(db *v1alpha1.Database) { db.Namespace = "elsewhere" }, []string{"does not belong to a project"}},
		} {
			t.Run(test.name, func(t *testing.T) { refused(t, c.Create(t.Context(), database("new", test.change)), test.want...) })
		}
	})

	change := func(t *testing.T, name string, change func(*v1alpha1.Database)) error {
		t.Helper()
		finish(t, c, client.ObjectKey{Namespace: "iso-apps", Name: name})
		var db v1alpha1.Database
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: "iso-apps", Name: name}, &db); err != nil {
			t.Fatal(err)
		}
		before := db.DeepCopy()
		change(&db)
		return c.Patch(t.Context(), &db, client.MergeFrom(before))
	}
	t.Run("a changed database", func(t *testing.T) {
		refused(t, change(t, "pair", func(db *v1alpha1.Database) { db.Spec.Storage = *amount("10Gi") }), "storage cannot shrink: it is 20Gi, and 10Gi was requested")
		refused(t, change(t, "pair", func(db *v1alpha1.Database) { db.Spec.Storage = *amount("50Gi") }), "storage: 60Gi requested, 40Gi available of 100Gi")
		refused(t, change(t, "pair", func(db *v1alpha1.Database) { db.Spec.ReadReplicas = 3 }), "CPU: 3 requested, 2 available of 4")
		refused(t, change(t, "pair", func(db *v1alpha1.Database) { db.Spec.Postgres.Version = "19" }), "cannot be upgraded to Postgres 19: it is not running as it should")
		// Starting needs the compute that being stopped gave back: 2 CPU are there, and then not.
		if err := change(t, "pair", func(db *v1alpha1.Database) { db.Spec.ReadReplicas = 1 }); err != nil {
			t.Fatal(err)
		}
		refused(t, change(t, "stopped", func(db *v1alpha1.Database) { db.Spec.State = v1alpha1.StateRunning }), "CPU: 2 requested, 1 available of 4")
	})

	t.Run("a deleted database", func(t *testing.T) {
		pair := client.ObjectKey{Namespace: "iso-apps", Name: "pair"}
		remove := func() error {
			var db v1alpha1.Database
			if err := c.Get(t.Context(), pair, &db); err != nil {
				t.Fatal(err)
			}
			return c.Delete(t.Context(), &db, client.DryRunAll)
		}
		refused(t, remove(), `deletion protection is on for the database "pair"`, "turn it off first")
		off := false
		if err := change(t, "pair", func(db *v1alpha1.Database) { db.Spec.DeletionProtection = &off }); err != nil {
			t.Fatal(err)
		}
		if err := remove(); err != nil {
			t.Error(err)
		}
		on := true
		if err := change(t, "pair", func(db *v1alpha1.Database) { db.Spec.DeletionProtection, db.Spec.Shape = &on, v1alpha1.ShapeSingle }); err != nil {
			t.Fatal(err)
		}
		refused(t, remove(), "deletion protection is on")
		if err := change(t, "pair", func(db *v1alpha1.Database) {
			db.Spec.DeletionProtection, db.Spec.Shape = nil, v1alpha1.ShapeHighlyAvailable
		}); err != nil {
			t.Fatal(err)
		}

		gone := &v1alpha1.DeletedDatabase{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "gone"}, Spec: v1alpha1.DeletedDatabaseSpec{UID: "12345678-0000", Database: database("gone", nil).Spec,
			Version: "18.4", Path: "apps/gone-12345678", DeletedAt: metav1.Now(), ExpiresAt: metav1.NewTime(time.Now().Add(time.Hour))}}
		if err := c.Create(t.Context(), gone); err != nil {
			t.Fatal(err)
		}
		small := database("gone", func(db *v1alpha1.Database) { db.Spec.Preset, db.Spec.Storage = "small", *amount("1Gi") })
		refused(t, c.Create(t.Context(), small, client.DryRunAll), `the name "gone" belongs to a database that was deleted`, "free again on")
		if err := c.Delete(t.Context(), gone); err != nil {
			t.Fatal(err)
		}
		if err := c.Create(t.Context(), small, client.DryRunAll); err != nil {
			t.Errorf("the name is not free again: %v", err)
		}
	})

	t.Run("a fourth database", func(t *testing.T) {
		small := func(db *v1alpha1.Database) { db.Spec.Preset, db.Spec.Storage = "small", *amount("1Gi") }
		if err := c.Create(t.Context(), database("third", small)); err != nil {
			t.Fatal(err)
		}
		refused(t, c.Create(t.Context(), database("fourth", small)), "databases: 1 requested, 0 available of 3")
	})

	t.Run("a project over a lowered quota can still get smaller", func(t *testing.T) {
		var p v1alpha1.Project
		if err := c.Get(t.Context(), client.ObjectKey{Name: "apps"}, &p); err != nil {
			t.Fatal(err)
		}
		before := p.DeepCopy()
		p.Spec.Quota.CPU = amount("1")
		if err := c.Patch(t.Context(), &p, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
		if err := change(t, "pair", func(db *v1alpha1.Database) { db.Spec.ReadReplicas = 0 }); err != nil {
			t.Error(err)
		}
		refused(t, change(t, "pair", func(db *v1alpha1.Database) { db.Spec.ReadReplicas = 1 }), "CPU: 1 requested, 0 available of 1")
	})

	t.Run("other kinds", func(t *testing.T) {
		in := metav1.ObjectMeta{Namespace: "iso-apps", Name: "new"}
		refused(t, c.Create(t.Context(), &v1alpha1.Backup{ObjectMeta: in, Spec: v1alpha1.BackupSpec{Database: "gone"}}), `has no database "gone"`)
		refused(t, c.Create(t.Context(), &v1alpha1.Credential{ObjectMeta: in, Spec: v1alpha1.CredentialSpec{Database: "gone", Access: v1alpha1.AccessOwner,
			Application: &v1alpha1.ApplicationTarget{Namespace: "shop", SecretName: "db"}}}), `has no database "gone"`)
		refused(t, c.Create(t.Context(), &v1alpha1.Restore{ObjectMeta: in, Spec: v1alpha1.RestoreSpec{Source: v1alpha1.RestoreSource{Database: "gone"}, Target: v1alpha1.RestoreTarget{Name: "pair"}}}),
			`already has a database "pair"`)
		restore := func(from v1alpha1.RestoreSource, to v1alpha1.RestoreTarget) error {
			return c.Create(t.Context(), &v1alpha1.Restore{ObjectMeta: in, Spec: v1alpha1.RestoreSpec{Source: from, Target: to}}, client.DryRunAll)
		}
		copied := v1alpha1.RestoreTarget{Name: "copied"}
		refused(t, restore(v1alpha1.RestoreSource{Database: "gone"}, copied), `there is no database "gone", and no backups of a deleted one`)
		refused(t, restore(v1alpha1.RestoreSource{Database: "pair"}, copied), `"pair" has no complete backup yet`)
		refused(t, restore(v1alpha1.RestoreSource{Database: "pair", Backup: "none"}, copied), `there is no backup "none" of a database "pair"`)
		now, early := metav1.Now(), metav1.NewTime(time.Now().Add(-time.Hour))
		past := &v1alpha1.DeletedDatabase{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "past"}, Spec: v1alpha1.DeletedDatabaseSpec{UID: "12345678-0000", Database: database("past", nil).Spec,
			Version: "18.4", Path: "apps/past-12345678", EarliestPoint: &early, LatestPoint: &now, DeletedAt: now, ExpiresAt: metav1.NewTime(time.Now().Add(time.Hour))}}
		if err := c.Create(t.Context(), past); err != nil {
			t.Fatal(err)
		}
		future := metav1.NewTime(time.Now().Add(time.Minute))
		refused(t, restore(v1alpha1.RestoreSource{Database: "past", PointInTime: &future}, copied), `can be restored to a time from`, "latest state")
		refused(t, restore(v1alpha1.RestoreSource{Database: "past", Backup: "b", PointInTime: &now}, copied), "not both")
		refused(t, restore(v1alpha1.RestoreSource{Database: "past"}, v1alpha1.RestoreTarget{Name: "copied", Storage: amount("1Gi")}), "1Gi was requested, and the source has 20Gi")
		refused(t, restore(v1alpha1.RestoreSource{Database: "past"}, copied), "CPU: 1 requested, 0 available of 1", "databases: 1 requested, 0 available of 3")
		foreign := database("copied", func(db *v1alpha1.Database) {
			db.Spec.Origin = &v1alpha1.Origin{From: "past", Database: "past", Path: "other/past-12345678"}
		})
		refused(t, c.Create(t.Context(), foreign), `not a folder with backups of project "apps"`)
		foreign.Spec.Origin.Path = "apps/../other"
		refused(t, c.Create(t.Context(), foreign), `not a folder with backups of project "apps"`)
		if err := c.Delete(t.Context(), past); err != nil {
			t.Fatal(err)
		}
		refused(t, c.Create(t.Context(), project("unknown-store", "nowhere")), `no object store "nowhere"`)
		negative := project("negative", "")
		negative.Spec.Quota.Storage = amount("-1Gi")
		refused(t, c.Create(t.Context(), negative), "cannot be less than 0")
		refused(t, c.Create(t.Context(), &v1alpha1.PlatformSettings{ObjectMeta: metav1.ObjectMeta{Name: "second"}}), "there is one PlatformSettings, and its name is default")
		var limits v1alpha1.PlatformSettings
		if err := c.Get(t.Context(), client.ObjectKey{Name: "default"}, &limits); err != nil {
			t.Fatal(err)
		}
		limits.Spec = v1alpha1.PlatformSettingsSpec{DefaultQuota: v1alpha1.Quota{Memory: amount("-1Gi")}}
		refused(t, c.Update(t.Context(), &limits), "cannot be less than 0")
		limits.Spec = v1alpha1.PlatformSettingsSpec{MaxCredentialHours: number(4)}
		refused(t, c.Update(t.Context(), &limits), "lasts 8 hours when they do not say, which is more than the most of 4 hours")
		var store v1alpha1.ObjectStore
		if err := c.Get(t.Context(), client.ObjectKey{Name: "main"}, &store); err != nil {
			t.Fatal(err)
		}
		store.Spec.Prefix = "elsewhere"
		refused(t, c.Update(t.Context(), &store), `cannot change while project "apps" uses it`)
		var apps v1alpha1.Project
		if err := c.Get(t.Context(), client.ObjectKey{Name: "apps"}, &apps); err != nil {
			t.Fatal(err)
		}
		apps.Spec.ObjectStore = "broken"
		refused(t, c.Update(t.Context(), &apps), `cannot change from "main" while it has 3 databases`)
		refused(t, c.Delete(t.Context(), &v1alpha1.ObjectStore{ObjectMeta: metav1.ObjectMeta{Name: "main"}}), `in use by project "apps"`)
		refused(t, c.Delete(t.Context(), &v1alpha1.ComputePreset{ObjectMeta: metav1.ObjectMeta{Name: "medium"}}), `in use, by database "pair"`)
		var preset v1alpha1.ComputePreset
		if err := c.Get(t.Context(), client.ObjectKey{Name: "small"}, &preset); err != nil {
			t.Fatal(err)
		}
		preset.Spec.Postgres.SharedBuffers = *amount("2Gi")
		refused(t, c.Update(t.Context(), &preset), "less than the memory of 1Gi")
	})

	t.Run("labels can change whatever became of the catalog", func(t *testing.T) {
		if err := c.Delete(t.Context(), &v1alpha1.PostgresCatalog{ObjectMeta: metav1.ObjectMeta{Name: "default"}}); err != nil {
			t.Fatal(err)
		}
		if err := change(t, "pair", func(db *v1alpha1.Database) { db.Labels = map[string]string{"team": "shop"} }); err != nil {
			t.Error(err)
		}
		if err := change(t, "pair", func(db *v1alpha1.Database) { db.Spec.Storage = *amount("21Gi") }); err != nil {
			t.Errorf("growing a database whose version is no longer published: %v", err)
		}
	})
}
