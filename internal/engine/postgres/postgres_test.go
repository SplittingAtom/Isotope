package postgres

import (
	"strings"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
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
	single, problem := describe(database(nil), small, catalog, nil)
	if problem != nil {
		t.Fatal(problem)
	}
	parameters := single.Spec.PostgresConfiguration.Parameters
	if single.Spec.Instances != 1 || *single.Spec.EnablePDB || single.Spec.PriorityClassName != "isotope-database" ||
		parameters["shared_buffers"] != "262144kB" || parameters["max_connections"] != "100" || len(single.Spec.PostgresConfiguration.Extensions) != 0 {
		t.Errorf("single: %+v", single.Spec)
	}
	vector, problem := describe(database(func(db *v1alpha1.Database) {
		db.Spec.Flavor, db.Spec.Shape, db.Spec.ReadReplicas = "vector", "highly-available", 1
	}), small, catalog, nil)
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
		"unknown extension": {func(db *v1alpha1.Database) { db.Spec.Postgres.Extensions = []string{"postgis"} }, "on offer are: vector"},
	} {
		cluster, problem := describe(database(test.change), small, catalog, nil)
		if cluster != nil || problem == nil || problem.Phase != v1alpha1.PhaseFailed || !strings.Contains(problem.Message, test.message) {
			t.Errorf("%s: %+v", name, problem)
		}
	}
}

// What the administrator publishes must not restart databases outside their windows.
func TestPublishingDoesNotChangeWhatRuns(t *testing.T) {
	catalog, small := defaults()
	vector := func(db *v1alpha1.Database) { db.Spec.Flavor = "vector" }
	running, problem := describe(database(vector), small, catalog, nil)
	if problem != nil {
		t.Fatal(problem)
	}
	entry := &catalog.Spec.Versions[0]
	entry.Version, entry.Image, entry.Extensions[0].Image = "18.7", "example.com/postgres:18.7", "example.com/vector:2"
	same, problem := describe(database(vector), small, catalog, running)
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
	if kept, problem := describe(database(vector), small, catalog, running); problem != nil || images(kept) != images(running) {
		t.Errorf("after pgvector was taken off the list: %+v", problem)
	}
	if _, problem := describe(database(func(db *v1alpha1.Database) { db.Spec.Postgres.Version = "19" }), small, catalog, running); problem == nil || !strings.Contains(problem.Message, "major upgrade") {
		t.Errorf("a changed major version: %+v", problem)
	}
}
