package postgres

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// Defaults are the three presets of R-PROV-3 and a catalog of the current versions. pgvector is
// in it because the Vector flavor needs it; ISO-14 adds the other extensions.
func (postgres) Defaults() []client.ObjectList {
	q := resource.MustParse
	preset := func(name, cpu, memory, buffers, cache, work, maintenance string, connections int32) v1alpha1.ComputePreset {
		return v1alpha1.ComputePreset{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.ComputePresetSpec{CPU: q(cpu), Memory: q(memory),
			Postgres: v1alpha1.PostgresPreset{SharedBuffers: q(buffers), EffectiveCacheSize: q(cache), WorkMem: q(work), MaintenanceWorkMem: q(maintenance), MaxConnections: connections}}}
	}
	version := func(major, minor string) v1alpha1.PostgresVersion {
		return v1alpha1.PostgresVersion{Major: major, Version: minor, Image: "ghcr.io/cloudnative-pg/postgresql:" + minor + "-minimal-trixie",
			Extensions: []v1alpha1.CatalogExtension{{Name: extensionVector, Image: "ghcr.io/cloudnative-pg/pgvector:0.8.7-" + major + "-trixie"}}}
	}
	return []client.ObjectList{
		&v1alpha1.PostgresCatalogList{Items: []v1alpha1.PostgresCatalog{{ObjectMeta: metav1.ObjectMeta{Name: catalogName},
			Spec: v1alpha1.PostgresCatalogSpec{Versions: []v1alpha1.PostgresVersion{version("18", "18.6"), version("19", "19.0")}}}}},
		// A quarter of the memory for Postgres' own cache, and three quarters as what it can count
		// on from the system, as Postgres' documentation advises.
		&v1alpha1.ComputePresetList{Items: []v1alpha1.ComputePreset{
			preset("small", "500m", "1Gi", "256Mi", "768Mi", "4Mi", "64Mi", 100),
			preset("medium", "1", "2Gi", "512Mi", "1536Mi", "4Mi", "128Mi", 200),
			preset("large", "2", "4Gi", "1Gi", "3Gi", "8Mi", "256Mi", 300),
		}},
	}
}
