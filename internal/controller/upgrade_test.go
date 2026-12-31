package controller_test

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/kubetest"
)

func TestMinorUpgrades(t *testing.T) {
	cluster := kubetest.StartWithAdmission(t)
	c := cluster.Client
	if err := cnpgv1.AddToScheme(c.Scheme()); err != nil {
		t.Fatal(err)
	}
	// 2027-01-06 is a Wednesday.
	var clock atomic.Pointer[time.Time]
	set := func(now time.Time) { clock.Store(&now) }
	wednesday := time.Date(2027, 1, 6, 12, 0, 0, 0, time.UTC)
	set(wednesday)
	startController(t, cluster.AsController(t), webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir}),
		func(o *controller.Options) { o.Clock = func() time.Time { return *clock.Load() } })
	quotaCounting(t, c)
	waitForPresets(t, c)
	workingStore(t, c)
	p := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "apps"}, Spec: v1alpha1.ProjectSpec{ObjectStore: "main", MaintenanceWindow: &v1alpha1.MaintenanceWindow{Day: "saturday", StartUTC: "04:00"}}}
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
	if err := c.Create(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
		Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: *amount("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}); err != nil {
		t.Fatal(err)
	}
	pretendRunning(t, c, key.Name)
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
	looks := 0
	// until has the controller look again and again: it does so by itself every minute.
	until := func(t *testing.T, what string, check func(*v1alpha1.Database) bool) {
		t.Helper()
		eventually(t, what, func() string {
			looks++
			// Not at every poll, or the controller never gets its own write in.
			if looks%20 == 1 {
				_ = change(t, func(db *v1alpha1.Database) {
					metav1.SetMetaDataAnnotation(&db.ObjectMeta, "example.com/look", fmt.Sprint(looks))
				})
			}
			if db := get(t); !check(db) {
				return fmt.Sprintf("%s, %+v, %+v", db.Status.Phase, db.Status.Upgrade, db.Status.LastOperation)
			}
			return ""
		})
	}
	publish := func(t *testing.T, version, image string) {
		t.Helper()
		var catalogs v1alpha1.PostgresCatalogList
		if err := c.List(t.Context(), &catalogs); err != nil || len(catalogs.Items) != 1 {
			t.Fatal(len(catalogs.Items), err)
		}
		catalog := &catalogs.Items[0]
		for i := range catalog.Spec.Versions {
			if v := &catalog.Spec.Versions[i]; v.Major == "18" {
				v.Version, v.Image = version, image
			}
		}
		if err := c.Update(t.Context(), catalog); err != nil {
			t.Fatal(err)
		}
	}
	image := func(t *testing.T) string {
		t.Helper()
		var running cnpgv1.Cluster
		if err := c.Get(t.Context(), key, &running); err != nil {
			t.Fatal(err)
		}
		return running.Spec.ImageName
	}
	held := func(t *testing.T) bool {
		t.Helper()
		var running cnpgv1.Cluster
		if err := c.Get(t.Context(), key, &running); err != nil {
			t.Fatal(err)
		}
		return running.Annotations["cnpg.io/reconcilePodSpec"] == "disabled"
	}
	until(t, "the database to run", func(db *v1alpha1.Database) bool {
		return db.Status.Phase == v1alpha1.PhaseReady && db.Status.LastOperation.Phase == v1alpha1.OperationSucceeded
	})
	first := image(t)
	if u := get(t).Status.Upgrade; u != nil {
		t.Errorf("there is an upgrade to %+v", u)
	}

	t.Run("a published version waits for the window of the project", func(t *testing.T) {
		publish(t, "18.90", "example.com/postgres:18.90")
		until(t, "the upgrade", func(db *v1alpha1.Database) bool { return db.Status.Upgrade != nil })
		u, saturday := get(t).Status.Upgrade, time.Date(2027, 1, 9, 4, 0, 0, 0, time.UTC)
		if u.Version != "18.90" || !u.Since.Time.Equal(wednesday) || u.DueAt.Time.Before(saturday) || !u.DueAt.Time.Before(saturday.Add(30*time.Minute)) ||
			!u.DeferrableUntil.Time.Equal(u.DueAt.AddDate(0, 0, 21)) { // The last Saturday within 28 days.
			t.Errorf("got %+v", u)
		}
		if now := image(t); now != first {
			t.Errorf("it runs %s already", now)
		}
	})

	t.Run("it can be put off up to the limit", func(t *testing.T) {
		until1 := metav1.NewTime(get(t).Status.Upgrade.DeferrableUntil.Add(time.Second))
		if err := change(t, func(db *v1alpha1.Database) { db.Spec.UpgradeNotBefore = &until1 }); err == nil || !strings.Contains(err.Error(), "can be put off until 2027-01-30T04:") {
			t.Errorf("got %v", err)
		}
		// The administrator allows less, and then as much as before.
		var limits v1alpha1.PlatformSettings
		if err := c.Get(t.Context(), client.ObjectKey{Name: v1alpha1.SettingsName}, &limits); err != nil {
			t.Fatal(err)
		}
		for _, allowed := range []struct {
			days *int32
			last string
		}{{number(14), "2027-01-16"}, {nil, "2027-01-30"}} {
			before := limits.DeepCopy()
			limits.Spec.MaxUpgradeDeferralDays = allowed.days
			if err := c.Patch(t.Context(), &limits, client.MergeFrom(before)); err != nil {
				t.Fatal(err)
			}
			until(t, "the limit "+allowed.last, func(db *v1alpha1.Database) bool {
				return db.Status.Upgrade.DeferrableUntil.UTC().Format(time.DateOnly) == allowed.last
			})
		}
		later := metav1.NewTime(wednesday.AddDate(0, 0, 10))
		if err := change(t, func(db *v1alpha1.Database) { db.Spec.UpgradeNotBefore = &later }); err != nil {
			t.Fatal(err)
		}
		until(t, "another time", func(db *v1alpha1.Database) bool { return db.Status.Upgrade.DueAt.After(later.Time) })
		set(time.Date(2027, 1, 9, 4, 45, 0, 0, time.UTC)) // The window it was put off from.
		until(t, "the change to be over", func(db *v1alpha1.Database) bool { return db.Status.LastOperation.Phase == v1alpha1.OperationSucceeded })
		if now := image(t); now != first {
			t.Errorf("it runs %s, though it was put off", now)
		}
		// A later version does not start the time again.
		publish(t, "18.91", "example.com/postgres:18.91")
		until(t, "the later version", func(db *v1alpha1.Database) bool { return db.Status.Upgrade.Version == "18.91" })
		if u := get(t).Status.Upgrade; !u.Since.Time.Equal(wednesday) {
			t.Errorf("got %+v", u)
		}
	})

	t.Run("it comes in the window", func(t *testing.T) {
		set(time.Date(2027, 1, 23, 4, 45, 0, 0, time.UTC))
		until(t, "the upgrade to be over", func(db *v1alpha1.Database) bool {
			return db.Status.Upgrade == nil && db.Status.Version == "18.91" && db.Status.LastOperation.Phase == v1alpha1.OperationSucceeded
		})
		if last := get(t).Status.LastOperation; last.Type != v1alpha1.OperationMinorUpgrade {
			t.Errorf("its operation is %+v", last)
		}
		if now := image(t); now != "example.com/postgres:18.91" {
			t.Errorf("it runs %s", now)
		}
	})

	t.Run("pods are replaced only in the window", func(t *testing.T) {
		until(t, "the pods to be let go", func(*v1alpha1.Database) bool { return !held(t) })
		set(time.Date(2027, 1, 27, 12, 0, 0, 0, time.UTC))
		until(t, "the pods to be held", func(*v1alpha1.Database) bool {
			// The time it was let go is long past. The controller may write back what it had read before.
			const released, past = "isotope.splittingatom.io/released-at", "2026-01-01T00:00:00Z"
			var running cnpgv1.Cluster
			if err := c.Get(t.Context(), key, &running); err != nil {
				t.Fatal(err)
			}
			if running.Annotations[released] != past {
				running.Annotations[released] = past
				_ = c.Update(t.Context(), &running) // It is looked at again.
			}
			return held(t)
		})
		set(time.Date(2027, 1, 30, 4, 45, 0, 0, time.UTC))
		until(t, "the pods to be let go in the next window", func(*v1alpha1.Database) bool { return !held(t) })
	})

	t.Run("it can be applied at once", func(t *testing.T) {
		set(time.Date(2027, 1, 27, 12, 0, 0, 0, time.UTC)) // The window is over.
		if err := change(t, func(db *v1alpha1.Database) { db.Spec.Postgres.Release = "18.99-00000000" }); err == nil || !strings.Contains(err.Error(), "there is no upgrade") {
			t.Errorf("got %v", err)
		}
		publish(t, "18.91", "example.com/postgres:18.91-rebuilt")
		until(t, "the same version again", func(db *v1alpha1.Database) bool { return db.Status.Upgrade != nil })
		if err := change(t, func(db *v1alpha1.Database) { db.Spec.Postgres.Release = "18.99-00000000" }); err == nil || !strings.Contains(err.Error(), "was requested") {
			t.Errorf("got %v", err)
		}
		if err := change(t, func(db *v1alpha1.Database) { db.Spec.Postgres.Release = db.Status.Upgrade.Release }); err != nil {
			t.Fatal(err)
		}
		until(t, "the image", func(*v1alpha1.Database) bool { return image(t) == "example.com/postgres:18.91-rebuilt" })
	})

	t.Run("an older version is no upgrade", func(t *testing.T) {
		publish(t, "18.90", "example.com/postgres:18.90")
		time.Sleep(time.Second)
		until(t, "a look", func(db *v1alpha1.Database) bool { return db.Status.Phase == v1alpha1.PhaseReady })
		if u := get(t).Status.Upgrade; u != nil {
			t.Errorf("got %+v", u)
		}
	})
}
