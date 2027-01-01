package postgres

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

func defaults() (*v1alpha1.PostgresCatalog, v1alpha1.ComputePresetSpec) {
	lists := New().Defaults()
	return &lists[0].(*v1alpha1.PostgresCatalogList).Items[0], lists[1].(*v1alpha1.ComputePresetList).Items[0].Spec
}

func database(change func(*v1alpha1.Database)) *v1alpha1.Database {
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Name: "notes", Namespace: "iso-apps"}, Spec: v1alpha1.DatabaseSpec{
		Engine: "postgres", Flavor: "standard", Shape: "single", Preset: "small", Storage: resource.MustParse("10Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	if change != nil {
		change(db)
	}
	return db
}

func TestWhatADatabaseBecomes(t *testing.T) {
	catalog, small := defaults()
	single, problem := describe(database(nil), small, catalog, nil, nil)
	if problem != nil {
		t.Fatal(problem)
	}
	parameters := single.Spec.PostgresConfiguration.Parameters
	if single.Spec.Instances != 1 || single.Spec.MaxStopDelay != 300 || *single.Spec.EnablePDB || single.Spec.PriorityClassName != "isotope-database" ||
		parameters["shared_buffers"] != "262144kB" || parameters["max_connections"] != "100" || len(single.Spec.PostgresConfiguration.Extensions) != 0 {
		t.Errorf("single: %+v", single.Spec)
	}
	// Only how often it is asked for: the other timings guard against two primaries.
	if lease := single.Spec.PrimaryLease; lease == nil || lease.RetryPeriodSeconds == nil || *lease.RetryPeriodSeconds != 1 ||
		lease.LeaseDurationSeconds != nil || lease.RenewDeadlineSeconds != nil || lease.ReleasedLeaseDurationSeconds != nil {
		t.Errorf("the lease: %+v", lease)
	}
	vector, problem := describe(database(func(db *v1alpha1.Database) {
		db.Spec.Flavor, db.Spec.Shape, db.Spec.ReadReplicas = "vector", "highly-available", 1
	}), small, catalog, nil, nil)
	if problem != nil {
		t.Fatal(problem)
	}
	if vector.Spec.Instances != 3 || !*vector.Spec.EnablePDB || vector.Spec.Affinity.PodAntiAffinityType != "required" ||
		vector.Spec.PostgresConfiguration.Parameters["maintenance_work_mem"] != "262144kB" ||
		len(vector.Spec.PostgresConfiguration.Extensions) != 1 || vector.Spec.ImageName != single.Spec.ImageName {
		t.Errorf("vector: %+v", vector.Spec)
	}
}

func TestWhatIsRefused(t *testing.T) {
	catalog, small := defaults()
	for name, test := range map[string]struct {
		change  func(*v1alpha1.Database)
		message string
	}{
		"reserved name":     {func(db *v1alpha1.Database) { db.Name = "postgres" }, "another name"},
		"unknown version":   {func(db *v1alpha1.Database) { db.Spec.Postgres.Version = "17" }, "the published versions are: 18, 19"},
		"unknown extension": {func(db *v1alpha1.Database) { db.Spec.Postgres.Extensions = []string{"plperl"} }, "on offer are: amcheck, autoinc"},
	} {
		cluster, problem := describe(database(test.change), small, catalog, nil, nil)
		if cluster != nil || problem == nil || problem.Phase != v1alpha1.PhaseFailed || !strings.Contains(problem.Message, test.message) {
			t.Errorf("%s: %+v", name, problem)
		}
	}
}

// What the administrator publishes must not restart databases outside their windows.
func TestPublishingDoesNotChangeWhatRuns(t *testing.T) {
	catalog, small := defaults()
	vector := func(db *v1alpha1.Database) { db.Spec.Flavor = "vector" }
	running, problem := describe(database(vector), small, catalog, nil, nil)
	if problem != nil {
		t.Fatal(problem)
	}
	entry := &catalog.Spec.Versions[0]
	entry.Version, entry.Image, entry.Extensions[0].Image = "18.7", "example.com/postgres:18.7", "example.com/vector:2"
	same, problem := describe(database(vector), small, catalog, running, nil)
	if problem != nil {
		t.Fatal(problem)
	}
	images := func(c *cnpgv1.Cluster) string {
		return c.Spec.ImageName + " " + c.Annotations[versionAnnotation] + " " + c.Spec.PostgresConfiguration.Extensions[0].ImageVolumeSource.Reference
	}
	if images(same) != images(running) {
		t.Errorf("it now runs %s, and ran %s", images(same), images(running))
	}
	entry.Extensions = nil
	if kept, problem := describe(database(vector), small, catalog, running, nil); problem != nil || images(kept) != images(running) {
		t.Errorf("after pgvector was taken off the list: %+v", problem)
	}
	if _, problem := describe(database(func(db *v1alpha1.Database) { db.Spec.Postgres.Version = "19" }), small, catalog, running, nil); problem == nil || !strings.Contains(problem.Message, "runs Postgres 18, and not 19") {
		t.Errorf("a changed major version: %+v", problem)
	}
}

func TestExtensionsLeaveInTheRightOrder(t *testing.T) {
	db := &v1alpha1.Database{Spec: v1alpha1.DatabaseSpec{Postgres: &v1alpha1.PostgresSpec{Version: "18", Extensions: []string{"citext"}}}}
	logical := &cnpgv1.Database{ObjectMeta: metav1.ObjectMeta{Generation: 2}, Spec: cnpgv1.DatabaseSpec{Extensions: []cnpgv1.ExtensionSpec{
		{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "vector", Ensure: cnpgv1.EnsureAbsent}},
		{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "hstore", Ensure: cnpgv1.EnsureAbsent}},
		{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "postgis", Ensure: cnpgv1.EnsurePresent}},
		{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "citext", Ensure: cnpgv1.EnsurePresent}}}},
		Status: cnpgv1.DatabaseStatus{ObservedGeneration: 2, Extensions: []cnpgv1.DatabaseObjectStatus{{Name: "vector", Applied: true}, {Name: "hstore", Message: "in use"}, {Name: "postgis", Applied: true}, {Name: "citext", Applied: true}}}}
	if got := leaving(db, logical); !slices.Equal(got, []string{"hstore", "postgis"}) {
		t.Errorf("leaving %v", got)
	}
	logical.Generation = 3 // What the status says is about an earlier list.
	if got := leaving(db, logical); !slices.Equal(got, []string{"vector", "hstore", "postgis"}) {
		t.Errorf("leaving %v on old news", got)
	}
	// The order is that of the need at first, and stays when nothing is known of it any more.
	logical.Spec.Extensions = append(logical.Spec.Extensions, cnpgv1.ExtensionSpec{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "pgrouting", Ensure: cnpgv1.EnsurePresent}})
	first := toDrop(db, logical, map[string]v1alpha1.CatalogExtension{"pgrouting": {Requires: []string{"postgis"}}})
	if !slices.Equal(first, []string{"vector", "hstore", "pgrouting", "postgis"}) {
		t.Errorf("dropping %v", first)
	}
	logical.Spec.Extensions = nil
	for _, name := range first {
		logical.Spec.Extensions = append(logical.Spec.Extensions, cnpgv1.ExtensionSpec{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: name, Ensure: cnpgv1.EnsureAbsent}})
	}
	if again := toDrop(db, logical, nil); !slices.Equal(again, first) {
		t.Errorf("the order changed to %v", again)
	}

	needs := map[string]v1alpha1.CatalogExtension{"a": {Requires: []string{"z"}}, "z": {Requires: []string{"m", "missing"}}, "loop": {Requires: []string{"loop"}}}
	if got := inOrder([]string{"a", "z", "m", "loop"}, needs); !slices.Equal(got, []string{"m", "z", "a", "loop"}) {
		t.Errorf("got %v", got)
	}
}

func TestWhyAnExtensionIsNotApplied(t *testing.T) {
	for _, test := range []struct {
		ensure          cnpgv1.EnsureOption
		message, reason string
		phase           v1alpha1.Phase
	}{
		{cnpgv1.EnsureAbsent, "cannot drop extension vector because other objects depend on it", "ExtensionInUse", v1alpha1.PhaseFailed},
		{cnpgv1.EnsurePresent, `extension "vector" is not available`, "ApplyingExtensions", v1alpha1.PhasePending},
		{cnpgv1.EnsureAbsent, "database is closed", "ApplyingExtensions", v1alpha1.PhasePending},
		{cnpgv1.EnsurePresent, "cannot drop extension e because other objects depend on it", "ApplyingExtensions", v1alpha1.PhasePending},
		{cnpgv1.EnsurePresent, `extension "timescaledb" must be preloaded`, "ApplyingExtensions", v1alpha1.PhasePending},
		{cnpgv1.EnsurePresent, "out of disk", "ExtensionFailed", v1alpha1.PhaseFailed},
	} {
		logical := &cnpgv1.Database{Spec: cnpgv1.DatabaseSpec{Extensions: []cnpgv1.ExtensionSpec{{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "e", Ensure: test.ensure}}}},
			Status: cnpgv1.DatabaseStatus{Extensions: []cnpgv1.DatabaseObjectStatus{{Name: "e", Message: test.message}}}}
		o := notApplied(engine.Observed{Phase: v1alpha1.PhasePending}, logical)
		if o.Phase != test.phase || o.Reason != test.reason || o.Lasting != (test.reason == "ExtensionInUse") {
			t.Errorf("%s: %+v", test.message, o)
		}
	}
}

var pinned = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

func TestTheCatalogIsWhole(t *testing.T) {
	for _, list := range (postgres{}).Defaults() {
		catalogs, ok := list.(*v1alpha1.PostgresCatalogList)
		if !ok {
			continue
		}
		for _, version := range catalogs.Items[0].Spec.Versions {
			if !pinned.MatchString(version.Image) {
				t.Errorf("the image of Postgres %s is not pinned: %s", version.Major, version.Image)
			}
			seen := map[string]bool{}
			for _, e := range version.Extensions {
				if seen[e.Name] {
					t.Errorf("%s is there twice for %s", e.Name, version.Major)
				}
				seen[e.Name] = true
				if e.Image != "" && !pinned.MatchString(e.Image) || e.Image != "" && !strings.Contains(e.Image, "-"+version.Major+"-trixie@") {
					t.Errorf("%s of Postgres %s has the image %s", e.Name, version.Major, e.Image)
				}
				for _, needed := range e.Requires {
					if definition(version, needed).Name == "" {
						t.Errorf("%s needs %s, which is not there", e.Name, needed)
					}
				}
			}
		}
	}
}
