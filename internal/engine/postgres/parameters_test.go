package postgres

import (
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

func defaultRules() *v1alpha1.ParameterPolicy {
	return &v1alpha1.ParameterPolicy{Spec: v1alpha1.ParameterPolicySpec{Parameters: tunable()}}
}

func says(t *testing.T, err error, want string) {
	t.Helper()
	switch {
	case want == "" && err != nil:
		t.Errorf("refused: %v", err)
	case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
		t.Errorf("got  %v\nwant %q", err, want)
	}
}

func TestTheDefaultPolicyFitsPostgres(t *testing.T) {
	says(t, postgres{}.CheckPolicy(defaultRules()), "")
	if len(settings) < 400 || len(tunable()) < 50 {
		t.Errorf("%d settings and %d rules", len(settings), len(tunable()))
	}
	for name := range settings {
		if strings.HasPrefix(name, "ssl") && locked[name] == "" {
			t.Errorf("%s is not locked", name)
		}
	}
}

func TestWhatAPolicyMayAllow(t *testing.T) {
	for _, test := range []struct {
		rule v1alpha1.ParameterRule
		want string
	}{
		{v1alpha1.ParameterRule{Name: "bgwriter_delay", Type: "duration", Min: "10ms", Max: "1s"}, ""},
		{v1alpha1.ParameterRule{Name: "timezone", Type: "enum", Values: []string{"UTC"}}, ""},
		{v1alpha1.ParameterRule{Name: "timezone", Type: "real"}, "give the type enum and the values"},
		{v1alpha1.ParameterRule{Name: "wal_level", Type: "enum", Values: []string{"replica"}, RestartRequired: true}, "is locked: replication"},
		{v1alpha1.ParameterRule{Name: "work_mem", Type: "size"}, "is locked: it follows from the compute preset"},
		{v1alpha1.ParameterRule{Name: "shared_preload_libraries", Type: "enum", Values: []string{"x"}, RestartRequired: true}, "is locked"},
		{v1alpha1.ParameterRule{Name: "jitt", Type: "duration"}, `Postgres has no parameter "jitt"`},
		{v1alpha1.ParameterRule{Name: "jit", Type: "integer"}, "of the type boolean, not integer"},
		{v1alpha1.ParameterRule{Name: "max_worker_processes", Type: "integer"}, "restartRequired has to be true"},
		{v1alpha1.ParameterRule{Name: "jit", Type: "boolean", RestartRequired: true}, "restartRequired has to be false"},
		{v1alpha1.ParameterRule{Name: "random_page_cost", Type: "real", Min: "-2"}, `min of the parameter "random_page_cost" is "-2"; Postgres takes a number from 0`},
		{v1alpha1.ParameterRule{Name: "deadlock_timeout", Type: "duration", Max: "10"}, `max of the parameter "deadlock_timeout" is "10"; Postgres takes a duration with its unit`},
		{v1alpha1.ParameterRule{Name: "deadlock_timeout", Type: "duration", Min: "2s", Max: "1s"}, "more than max"},
		{v1alpha1.ParameterRule{Name: "track_functions", Type: "enum", Values: []string{"some"}}, "Postgres takes one of: none; pl; all"},
	} {
		says(t, postgres{}.CheckPolicy(&v1alpha1.ParameterPolicy{Spec: v1alpha1.ParameterPolicySpec{Parameters: []v1alpha1.ParameterRule{test.rule}}}), test.want)
	}
}

func TestWhatADatabaseMayBeSetTo(t *testing.T) {
	db := func(parameters map[string]string, extensions ...string) *v1alpha1.Database {
		return &v1alpha1.Database{Spec: v1alpha1.DatabaseSpec{Storage: resource.MustParse("10Gi"),
			Postgres: &v1alpha1.PostgresSpec{Version: "18", Extensions: extensions, Parameters: parameters}}}
	}
	for _, test := range []struct{ name, value, want string }{
		{"statement_timeout", "30s", ""},
		{"statement_timeout", "1.5 min", ""},
		{"statement_timeout", "0", ""},
		{"statement_timeout", "24h", ""},
		{"statement_timeout", "5000", `takes a duration with its unit, such as "30s", from 0 to 1d`},
		{"statement_timeout", "25h", "from 0 to 1d"},
		{"statement_timeout", "-5s", "from 0 to 1d"},
		{"statement_timeout", "30s'\nfsync = off", "from 0 to 1d"},
		{"temp_buffers", "64MB", ""},
		{"temp_buffers", "64mb", `an amount with its unit, such as "64MB", from 800kB to 256MB`},
		{"temp_buffers", "1.5MB", "from 800kB to 256MB"},
		{"temp_file_limit", "-1", ""},
		{"temp_file_limit", "-1GB", "from -1 to 1TB"},
		{"random_page_cost", "1.1", ""},
		{"random_page_cost", "NaN", "a number from 0.1 to 100"},
		{"random_page_cost", "1e999", "a number from 0.1 to 100"},
		{"default_statistics_target", "1.5", "a whole number from 1 to 10000"},
		{"jit", "off", ""},
		{"jit", "maybe", "takes on or off"},
		{"plan_cache_mode", "force_custom_plan", ""},
		{"plan_cache_mode", "best", "one of: auto; force_generic_plan; force_custom_plan"},
		{"max_wal_size", "10GB", "less than the storage of 10Gi"},
		{"min_wal_size", "2GB", "min_wal_size is 2GB, which has to be less than max_wal_size, 1GB"},
		{"pg_stat_statements.track_utility", "on", "is locked: with it on, passwords"},
		{"shared_buffers", "1GB", "is locked: it follows from the compute preset"},
		{"archive_command", "/bin/true", "is locked: replication, backups"},
		{"bgwriter_delay", "1s", "cannot be set; those that can are: autovacuum_analyze_scale_factor, "},
		{"hnsw.ef_search", "100", `belongs to the extension "vector", which is not enabled`},
		{"pgaudit.log", "ddl", `belongs to the extension "pgaudit", which is not enabled`},
	} {
		says(t, checkParameters(defaultRules(), nil, db(map[string]string{test.name: test.value})), test.want)
	}

	says(t, checkParameters(defaultRules(), nil, db(map[string]string{"hnsw.ef_search": "100"}, "vector")), "")
	set := map[string]string{"bgwriter_delay": "1s", "jit": "off"}
	says(t, checkParameters(defaultRules(), db(set), db(set)), "") // The administrator took it off the list.
	says(t, checkParameters(defaultRules(), db(set), db(map[string]string{"bgwriter_delay": "2s"})), "cannot be set")
	says(t, checkParameters(&v1alpha1.ParameterPolicy{}, nil, db(set)), "allows none")
	newer := &v1alpha1.ParameterPolicy{Spec: v1alpha1.ParameterPolicySpec{Parameters: []v1alpha1.ParameterRule{{Name: "io_min_workers", Type: "integer"}}}}
	says(t, checkParameters(newer, nil, db(map[string]string{"io_min_workers": "2"})), `Postgres 18 has no parameter "io_min_workers"`)

	got := restartingParameters(db(map[string]string{"jit": "off", "max_worker_processes": "20", "max_prepared_transactions": "5"}), db(map[string]string{"jit": "on", "max_prepared_transactions": "5", "track_commit_timestamp": "on"}), defaultRules())
	if !slices.Equal(got, []string{"max_worker_processes", "track_commit_timestamp"}) {
		t.Errorf("restarting: %v", got)
	}
}
