package postgres

import (
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// Defaults are the three presets of R-PROV-3 and a catalog of the current versions. Its
// extensions are those of Postgres and those that the CloudNativePG project publishes.
func (postgres) Defaults() []client.ObjectList {
	q := resource.MustParse
	preset := func(name, cpu, memory, buffers, cache, work, maintenance string, connections int32) v1alpha1.ComputePreset {
		return v1alpha1.ComputePreset{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.ComputePresetSpec{CPU: q(cpu), Memory: q(memory),
			Postgres: v1alpha1.PostgresPreset{SharedBuffers: q(buffers), EffectiveCacheSize: q(cache), WorkMem: q(work), MaintenanceWorkMem: q(maintenance), MaxConnections: connections}}}
	}
	version := func(major, minor string, more ...v1alpha1.CatalogExtension) v1alpha1.PostgresVersion {
		return v1alpha1.PostgresVersion{Major: major, Version: minor, Image: image("postgresql", minor, "minimal"), Extensions: append(offer(major), more...)}
	}
	return []client.ObjectList{
		&v1alpha1.PostgresCatalogList{Items: []v1alpha1.PostgresCatalog{{ObjectMeta: metav1.ObjectMeta{Name: catalogName},
			Spec: v1alpha1.PostgresCatalogSpec{Versions: []v1alpha1.PostgresVersion{
				// The Apache edition; the other may not be offered as a service.
				version("18", "18.7", v1alpha1.CatalogExtension{Name: "timescaledb", Image: image("timescaledb-oss", "2.32.0", "18"), PreloadLibrary: "timescaledb"}),
				version("19", "19.0", v1alpha1.CatalogExtension{Name: "pg_stash_advice"}),
			}}}}},
		// A quarter of the memory for Postgres' own cache, and three quarters as what it can count
		// on from the system, as Postgres' documentation advises.
		&v1alpha1.ComputePresetList{Items: []v1alpha1.ComputePreset{
			preset("small", "500m", "1Gi", "256Mi", "768Mi", "4Mi", "64Mi", 100),
			preset("medium", "1", "2Gi", "512Mi", "1536Mi", "4Mi", "128Mi", 200),
			preset("large", "2", "4Gi", "1Gi", "3Gi", "8Mi", "256Mi", 300),
		}},
		&v1alpha1.ParameterPolicyList{Items: []v1alpha1.ParameterPolicy{{ObjectMeta: metav1.ObjectMeta{Name: policyName},
			Spec: v1alpha1.ParameterPolicySpec{Parameters: tunable()}}}},
	}
}

// builtIn are the extensions in Postgres' own image, for every major version. Two are missing:
// plpgsql is always there, and pg_stat_statements is always enabled by Isotope.
var builtIn = strings.Fields(`amcheck autoinc bloom btree_gin btree_gist citext cube dblink dict_int dict_xsyn earthdistance
	file_fdw fuzzystrmatch hstore insert_username intagg intarray isn lo ltree moddatetime pageinspect pg_buffercache
	pg_freespacemap pg_logicalinspect pg_prewarm pg_surgery pg_trgm pg_visibility pg_walinspect pgcrypto pgrowlocks
	pgstattuple postgres_fdw refint seg sslinfo tablefunc tcn tsm_system_rows tsm_system_time unaccent uuid-ossp xml2`)

// digests pin the images. The project builds an extension again under the same tag when there
// is a new minor version of Postgres, and that build may not load in an older one: the server
// then does not start. So the images of a major version were tried together, and change
// together.
var digests = map[string]string{
	"pgaudit:18.1-18-trixie":            "sha256:fefccb87d628e0246e707fc2251c5851ea6d641694d413730acdc9aec6962ab8",
	"pgaudit:19.0-19-trixie":            "sha256:caa5b022ef2fc74033e400605de2ea9c3c0bed022ed9badab7f9fc4944c63121",
	"pg-ivm:1.17-18-trixie":             "sha256:fd7c8ca3c8d39032a7796f929c2ab624923435553e4ded6e3e05841e4dc35fd7",
	"pg-ivm:1.17-19-trixie":             "sha256:b58adfc3764fbded17cc33384c944f3da5f8ed23aa985bac39ad93b7ab50c834",
	"pgrouting:4.1.0-18-trixie":         "sha256:24639f1743debe72e3668938a6e8cdf0c5e9182fb3c501e485b506fc72217031",
	"pgrouting:4.1.0-19-trixie":         "sha256:2b4ea32adc58b0a22c57a1eaabf3456274cb2528e755f96386527fca719fbbd1",
	"pgvector:0.8.7-18-trixie":          "sha256:15b5b18ae018529f6b68045affa6cbeb36bbda63079451a215e51b3ae85b64a7",
	"pgvector:0.8.7-19-trixie":          "sha256:791583eba7f8ac1c213baf1aa411fe32c736ae3f8f10c6f3ab921c362d79358f",
	"postgis-extension:3.7.0-18-trixie": "sha256:84b8fd4b788944fb9cf3faa95a0189aaf301879e69b060c43eaa63b073a4dd5b",
	"postgis-extension:3.7.0-19-trixie": "sha256:16940d1bcd9e290d35b3073bb624a209b721cf4232c2c9a51287d8f81942cd58",
	"postgresql:18.7-minimal-trixie":    "sha256:f438b123b736732a3632dd6475336f28f5ba6f0ae947f0a857d554b03d4d980d",
	"postgresql:19.0-minimal-trixie":    "sha256:6d49d27c46357c97e4e6b3226c5a7128abf20f342ee8efb5571ac501c64ba800",
	"timescaledb-oss:2.32.0-18-trixie":  "sha256:005aca00c18cf4bf36ee61c377f987f07af2b7b64eb78995e4fcb6122c1fe436",
}

func image(name, version, build string) string {
	tag := name + ":" + version + "-" + build + "-trixie"
	return "ghcr.io/cloudnative-pg/" + tag + "@" + digests[tag]
}

// offer lists the extensions of a major version. The project publishes two more images that
// are not here: pg_crash stops the server on purpose, and wal2json is not enabled in a database.
func offer(major string) []v1alpha1.CatalogExtension {
	audit := map[string]string{"18": "18.1", "19": "19.0"}[major]
	all := []v1alpha1.CatalogExtension{
		{Name: extensionVector, Image: image("pgvector", "0.8.7", major)},
		{Name: "postgis", Image: image("postgis-extension", "3.7.0", major), LibraryPaths: []string{"system"},
			Environment: map[string]string{"GDAL_DATA": "${image_root}/share/gdal", "PROJ_DATA": "${image_root}/share/proj"}},
		{Name: "pgrouting", Image: image("pgrouting", "4.1.0", major), Requires: []string{"postgis"}},
		{Name: "pg_ivm", Image: image("pg-ivm", "1.17", major), PreloadLibrary: "pg_ivm"},
		// The operator removes it again unless one of its settings is there.
		{Name: "pgaudit", Image: image("pgaudit", audit, major), PreloadLibrary: "pgaudit", Settings: map[string]string{"pgaudit.log": "ddl"}},
	}
	for _, name := range builtIn {
		e := v1alpha1.CatalogExtension{Name: name}
		if name == "earthdistance" {
			e.Requires = []string{"cube"}
		}
		all = append(all, e)
	}
	return all
}

// tunable is the policy a new installation starts with: what tuning an application asks for, in
// ranges that the smallest preset starts with. The type and the restart flag are Postgres' own.
func tunable() []v1alpha1.ParameterRule {
	var rules []v1alpha1.ParameterRule
	for line := range strings.Lines(defaultPolicy) {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		r := v1alpha1.ParameterRule{Name: f[0], Type: settings[f[0]].Type, RestartRequired: settings[f[0]].RestartRequired}
		switch {
		case r.Type == typeEnum:
			r.Values = settings[f[0]].Values
		case r.Type == "string":
			r.Type, r.Values = typeEnum, strings.Split(strings.ReplaceAll(f[1], "_", " "), "|")
		case len(f) == 3:
			r.Min, r.Max = f[1], f[2]
		}
		rules = append(rules, r)
	}
	return rules
}

const defaultPolicy = `
statement_timeout                     0      1d
lock_timeout                          0      1d
transaction_timeout                   0      1d
idle_in_transaction_session_timeout   0      1d
idle_session_timeout                  0      7d
deadlock_timeout                      100ms  1min

max_wal_size                          128MB  16GB
min_wal_size                          80MB   16GB
checkpoint_timeout                    1min   1h
checkpoint_completion_target          0.1    1
wal_compression
temp_file_limit                       -1     1TB
temp_buffers                          800kB  256MB
hash_mem_multiplier                   1      8
gin_pending_list_limit                64kB   256MB

random_page_cost                      0.1    100
seq_page_cost                         0.1    100
effective_io_concurrency              0      1000
maintenance_io_concurrency            0      1000
default_statistics_target             1      10000
from_collapse_limit                   1      20
join_collapse_limit                   1      20
geqo_threshold                        2      20
cursor_tuple_fraction                 0      1
constraint_exclusion
plan_cache_mode
enable_partitionwise_join
enable_partitionwise_aggregate
jit

max_worker_processes                  16     64
max_parallel_workers                  0      64
max_parallel_workers_per_gather       0      16
max_parallel_maintenance_workers      0      16
max_locks_per_transaction             64     1024
max_prepared_transactions             0      500

autovacuum_max_workers                1      16
autovacuum_naptime                    5s     1h
autovacuum_vacuum_threshold           0      1000000000
autovacuum_vacuum_scale_factor        0      1
autovacuum_vacuum_insert_threshold    -1     1000000000
autovacuum_vacuum_insert_scale_factor 0      1
autovacuum_analyze_threshold          0      1000000000
autovacuum_analyze_scale_factor       0      1
autovacuum_vacuum_cost_limit          -1     10000
autovacuum_vacuum_cost_delay          0      100ms
autovacuum_freeze_max_age             100000000 1500000000
vacuum_cost_limit                     1      10000
vacuum_cost_delay                     0      100ms

default_transaction_isolation
default_toast_compression
track_commit_timestamp
track_io_timing
track_functions
track_activity_query_size             1kB    64kB
log_lock_waits
log_temp_files                        -1     1TB
log_autovacuum_min_duration           -1     1d
log_min_duration_statement            -1     1d
pg_stat_statements.track
pg_stat_statements.max                1000   50000

hnsw.ef_search                        1      1000
hnsw.iterative_scan
hnsw.max_scan_tuples                  1      1000000
ivfflat.probes                        1      32768
ivfflat.iterative_scan
pg_trgm.similarity_threshold          0      1
pg_trgm.word_similarity_threshold     0      1
pgaudit.log                           none|ddl|ddl,_role|ddl,_role,_write|all,_-misc
`
