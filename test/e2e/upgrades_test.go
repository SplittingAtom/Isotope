//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// upgrades publishes an older minor version, makes a database, and publishes the later one. It
// runs by itself, because the catalog is everybody's.
func upgrades(t *testing.T, c client.Client) {
	const name = "ages"
	key := client.ObjectKey{Namespace: namespace, Name: name}
	var catalogs v1alpha1.PostgresCatalogList
	if err := c.List(t.Context(), &catalogs); err != nil || len(catalogs.Items) != 1 {
		t.Fatal(len(catalogs.Items), err)
	}
	publish := func(t *testing.T, version, image string) (was v1alpha1.PostgresVersion) {
		t.Helper()
		var catalog v1alpha1.PostgresCatalog
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(&catalogs.Items[0]), &catalog); err != nil {
			t.Fatal(err)
		}
		for i := range catalog.Spec.Versions {
			if v := &catalog.Spec.Versions[i]; v.Major == "18" {
				was = *v
				v.Version, v.Image = version, image
			}
		}
		if err := c.Update(t.Context(), &catalog); err != nil {
			t.Fatal(err)
		}
		return was
	}
	now := publish(t, "18.6", "ghcr.io/cloudnative-pg/postgresql:18.6-minimal-trixie")
	published := false
	t.Cleanup(func() {
		if !published {
			publish(t, now.Version, now.Image)
		}
	})
	if err := c.Create(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.DatabaseSpec{
		Preset: "half", Shape: v1alpha1.ShapeHighlyAvailable, Flavor: "vector", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}); err != nil {
		t.Fatal(err)
	}
	first := waitReady(t, c, name)
	if out, err := sql(t, name, "show server_version"); err != nil || !strings.HasPrefix(out, "18.6") {
		t.Fatalf("it runs %q, %v", out, err)
	}
	_ = startClient(t, c, name)
	waited := startWriters(t, name, first.Status.Endpoints.Pooled)
	time.Sleep(5 * time.Second)
	waited(t)

	publish(t, now.Version, now.Image)
	published = true
	db := &v1alpha1.Database{}
	within(t, 3*time.Minute, "the upgrade to wait", func() string {
		if err := c.Get(t.Context(), key, db); err != nil {
			return err.Error()
		}
		if u := db.Status.Upgrade; u == nil || u.Version != now.Version {
			return fmt.Sprintf("%+v", u)
		}
		return ""
	})
	if !db.Status.Upgrade.DueAt.After(time.Now()) || db.Status.Version != "18.6" {
		t.Errorf("it runs %s, with %+v", db.Status.Version, db.Status.Upgrade)
	}
	// A window that is open now, and past the first half hour over which databases begin.
	opened := time.Now().UTC().Add(-40 * time.Minute)
	before := db.DeepCopy()
	db.Spec.MaintenanceWindow = &v1alpha1.MaintenanceWindow{Day: strings.ToLower(opened.Weekday().String()), StartUTC: opened.Format("15:04")}
	if err := c.Patch(t.Context(), db, client.MergeFrom(before)); err != nil {
		t.Fatal(err)
	}
	within(t, 8*time.Minute, "the upgrade", func() string {
		if err := c.Get(t.Context(), key, db); err != nil {
			return err.Error()
		}
		last := db.Status.LastOperation
		if db.Status.Version != now.Version || last.Type != v1alpha1.OperationMinorUpgrade || last.Phase != v1alpha1.OperationSucceeded {
			return fmt.Sprintf("it runs %s, and %+v", db.Status.Version, last)
		}
		return ""
	})
	time.Sleep(3 * time.Second)
	longest, usual, during := waited(t)
	t.Logf("a client could not write for at most %s, usually %s; %s", longest, usual, during)
	if longest > target {
		t.Errorf("a client could not write for %s, and %s is allowed", longest, target)
	}
	for _, pod := range strings.Fields(must(t, "get", "pods", "-l", "cnpg.io/podRole=instance,cnpg.io/cluster="+name, "-o", "jsonpath={.items[*].metadata.name}")) {
		if out := must(t, "exec", pod, "-c", "postgres", "--", "psql", "-qAt", "-c", "show server_version"); !strings.HasPrefix(out, now.Version) {
			t.Errorf("%s runs %s", pod, out)
		}
	}
}
