package postgres

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/project"
)

// +kubebuilder:rbac:groups=monitoring.coreos.com,resources=podmonitors,verbs=create;patch

const (
	container     = "postgres"
	clusterLabel  = "cnpg.io/cluster"
	instanceLabel = "cnpg.io/podRole"
)

func instancesOf(db *v1alpha1.Database) map[string]string {
	return map[string]string{clusterLabel: db.Name, instanceLabel: "instance"}
}

// monitor has Prometheus scrape every instance, and say of which project and database each series
// is. Of the hundreds of settings only those that something is measured against are kept.
func monitor(db *v1alpha1.Database) *monitoringv1.PodMonitor {
	const keep = "__tmp_keep"
	set := func(label, value string) monitoringv1.RelabelConfig {
		return monitoringv1.RelabelConfig{Action: "replace", TargetLabel: label, Replacement: &value}
	}
	return &monitoringv1.PodMonitor{
		ObjectMeta: metav1.ObjectMeta{Name: db.Name, Namespace: db.Namespace},
		Spec: monitoringv1.PodMonitorSpec{
			Selector: metav1.LabelSelector{MatchLabels: instancesOf(db)},
			PodMetricsEndpoints: []monitoringv1.PodMetricsEndpoint{{
				Port:           ptr.To("metrics"),
				RelabelConfigs: []monitoringv1.RelabelConfig{set("project", projectOf(db)), set("database", db.Name)},
				MetricRelabelConfigs: []monitoringv1.RelabelConfig{
					{Action: "replace", SourceLabels: []monitoringv1.LabelName{"name"}, Regex: "max_connections|superuser_reserved_connections|archive_timeout", TargetLabel: keep, Replacement: ptr.To("yes")},
					{Action: "drop", SourceLabels: []monitoringv1.LabelName{"__name__", keep}, Regex: "cnpg_pg_settings_setting;"},
					{Action: "labeldrop", Regex: keep},
				},
			}},
		},
	}
}

func projectOf(db *v1alpha1.Database) string {
	return strings.TrimPrefix(db.Namespace, project.Namespace(""))
}

// Series are read from what the operator's instances, the kubelet and Isotope's controller export.
func (postgres) Series(db *v1alpha1.Database, preset v1alpha1.ComputePresetSpec) []engine.Series {
	own := fmt.Sprintf("namespace=%q,database=%q", db.Namespace, db.Name)
	theirs := fmt.Sprintf(`namespace=%q,pod=~"%s-[0-9]+",container=%q`, db.Namespace, db.Name, container)
	isotope := fmt.Sprintf("project=%q,database=%q", projectOf(db), db.Name)
	now := func(query string) func(time.Duration) string { return func(time.Duration) string { return query } }
	seconds := func(d time.Duration) int { return int(d.Seconds()) }
	return []engine.Series{
		{Name: engine.CPU, Unit: "cores", Limit: preset.CPU.AsApproximateFloat64(), Query: func(window time.Duration) string {
			return fmt.Sprintf("max by (pod) (rate(container_cpu_usage_seconds_total{%s}[%ds]))", theirs, seconds(window))
		}},
		{Name: engine.Memory, Unit: "bytes", Limit: preset.Memory.AsApproximateFloat64(), Query: now(fmt.Sprintf("max by (pod) (container_memory_working_set_bytes{%s})", theirs))},
		{Name: engine.Storage, Unit: "bytes", Limit: db.Spec.Storage.AsApproximateFloat64(), Query: now(fmt.Sprintf(`sum by (pod) (cnpg_pg_database_size_bytes{%[1]s}) + sum by (pod) (cnpg_collector_pg_wal{%[1]s,value="size"})`, own))},
		{Name: engine.Connections, Unit: "connections", LimitQuery: fmt.Sprintf(`max(cnpg_pg_settings_setting{%s,name="max_connections"})`, own), Query: now(fmt.Sprintf("sum by (pod) (cnpg_backends_total{%s})", own))},
		{Name: engine.Transactions, Unit: "per second", Query: func(window time.Duration) string {
			return fmt.Sprintf("sum by (pod) (rate(cnpg_pg_stat_database_xact_commit{%[1]s}[%[2]ds])) + sum by (pod) (rate(cnpg_pg_stat_database_xact_rollback{%[1]s}[%[2]ds]))", own, seconds(window))
		}},
		// The primary has none. A database without replicas has no line here.
		{Name: engine.ReplicationLag, Unit: "seconds", Query: now(fmt.Sprintf("max by (pod) (cnpg_pg_replication_lag{%[1]s} and on (pod) cnpg_pg_replication_in_recovery{%[1]s} == 1)", own))},
		{Name: engine.RecoverableWindow, Unit: "seconds", Query: now(fmt.Sprintf("max(isotope_database_recoverable_until_timestamp_seconds{%[1]s} - isotope_database_recoverable_from_timestamp_seconds{%[1]s})", isotope))},
	}
}

// Reads is as little as it can be: the logs of the database, and how to log in to it as Isotope.
func (postgres) Reads(db *v1alpha1.Database) []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"list"}},
		{APIGroups: []string{""}, Resources: []string{"pods/log"}, Verbs: []string{"get"}},
		{APIGroups: []string{""}, Resources: []string{"secrets"}, ResourceNames: []string{managerName(db), db.Name + "-ca"}, Verbs: []string{"get"}},
	}
}

// longest is how much of a statement is shown.
const longest = 4000

// TopQueries reads pg_stat_statements, without what Isotope and the operator do themselves.
func (p postgres) TopQueries(ctx context.Context, c client.Client, db *v1alpha1.Database, order engine.QueryOrder, limit int) (engine.TopQueries, error) {
	by, ok := map[engine.QueryOrder]string{engine.ByTotalTime: "sum(s.total_exec_time)", engine.ByMeanTime: "sum(s.total_exec_time) / greatest(sum(s.calls), 1)", engine.ByCalls: "sum(s.calls)", engine.ByRows: "sum(s.rows)"}[order]
	if !ok {
		return engine.TopQueries{}, fmt.Errorf("no order %q", order)
	}
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		return engine.TopQueries{}, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	var schema string
	if err := conn.QueryRow(ctx, "SELECT extnamespace::regnamespace::text FROM pg_extension WHERE extname = 'pg_stat_statements'").Scan(&schema); errors.Is(err, pgx.ErrNoRows) {
		return engine.TopQueries{Queries: []engine.Query{}}, nil // The operator has not made it yet.
	} else if err != nil {
		return engine.TopQueries{}, err
	}
	var top engine.TopQueries
	if err := conn.QueryRow(ctx, "SELECT stats_reset FROM "+schema+".pg_stat_statements_info").Scan(&top.Since); err != nil {
		return engine.TopQueries{}, err
	}
	milliseconds := func(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }
	// Each statement that somebody runs through Isotope has a role of its own, which is gone
	// afterwards. The same statement counts as one all the same.
	rows, err := conn.Query(ctx, `SELECT coalesce(s.queryid, 0)::text, left(min(s.query), $1), who.name, sum(s.calls)::bigint, sum(s.rows)::bigint, sum(s.total_exec_time), sum(s.total_exec_time) / greatest(sum(s.calls), 1),
			max(s.max_exec_time), sum(s.shared_blks_hit)::bigint, sum(s.shared_blks_read)::bigint
		FROM `+schema+`.pg_stat_statements s LEFT JOIN pg_roles r ON r.oid = s.userid CROSS JOIN LATERAL (SELECT CASE WHEN starts_with(r.rolname, $4) THEN '' ELSE coalesce(r.rolname, '') END AS name) who
		WHERE s.dbid = (SELECT oid FROM pg_database WHERE datname = current_database()) AND who.name <> ALL ($2)
		GROUP BY s.queryid, who.name ORDER BY `+by+` DESC, s.queryid LIMIT $3`, longest, []string{"postgres", "streaming_replica", "cnpg_metrics_exporter", manager, keeper}, limit, guestPrefix)
	if err != nil {
		return engine.TopQueries{}, err
	}
	top.Queries, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (engine.Query, error) {
		var q engine.Query
		var total, mean, most float64
		err := row.Scan(&q.ID, &q.Text, &q.Role, &q.Calls, &q.Rows, &total, &mean, &most, &q.BlocksHit, &q.BlocksRead)
		q.Text, q.Total, q.Mean, q.Max = hush(q.Text), milliseconds(total), milliseconds(mean), milliseconds(most)
		return q, err
	})
	return top, err
}

// secrets are what somebody may have written into a statement that then failed, and that Postgres
// quotes in its log.
var secrets = []struct {
	like *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?i)(\bpassword\s*(?:=\s*)?)E?'(?:[^'\\]|''|\\.)*('|$)`), "${1}'***'"},
	{regexp.MustCompile(`(?i)(\bpassword=)[^\s'"&]+`), "${1}***"},
	// Postgres quotes the text that a statement goes wrong at, which can be a password.
	{regexp.MustCompile(`(?s)(at or near "[EeUuNn]?&?').*`), "${1}***'\""},
	{regexp.MustCompile(`SCRAM-SHA-256\$[^'"\s]+`), "***"},
	{regexp.MustCompile(`(://[^:/@\s]+:)[^@\s]+@`), "${1}***@"},
}

func hush(text string) string {
	for _, s := range secrets {
		text = s.like.ReplaceAllString(text, s.with)
	}
	return text
}

// severities are those of Postgres, from the least serious on.
var severities = []string{"DEBUG", "LOG", "INFO", "NOTICE", "WARNING", "ERROR", "FATAL", "PANIC"}

// Logs reads what Postgres logged. The operator writes that as JSON, among lines of its own.
func (p postgres) Logs(ctx context.Context, c client.Client, db *v1alpha1.Database, which engine.LogQuery) ([]engine.LogLine, error) {
	if p.logs == nil {
		return nil, errors.New("logs cannot be read here")
	}
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.InNamespace(db.Namespace), client.MatchingLabels(instancesOf(db))); err != nil {
		return nil, err
	}
	least := slices.Index(severities, map[engine.Severity]string{engine.Warnings: "WARNING", engine.Errors: "ERROR"}[which.Severity])
	all := []engine.LogLine{}
	var failed error
	read := 0
	for i := range pods.Items {
		pod := &pods.Items[i]
		if which.Instance != "" && pod.Name != which.Instance {
			continue
		}
		options := &corev1.PodLogOptions{Container: container, TailLines: ptr.To(int64(max(2000, 5*which.Limit)))}
		if !which.Since.IsZero() {
			options.SinceTime = ptr.To(metav1.NewTime(which.Since))
		}
		text, err := p.logs(ctx, pod.Namespace, pod.Name, options)
		if err != nil {
			failed = err // One that is just starting has none.
			continue
		}
		read++
		for line := range strings.Lines(text) {
			if l, ok := parse(line); ok && slices.Index(severities, l.Severity) >= least && !l.Time.Before(which.Since) {
				l.Instance = pod.Name
				all = append(all, l)
			}
		}
	}
	if read == 0 && failed != nil {
		return nil, failed
	}
	slices.SortStableFunc(all, func(a, b engine.LogLine) int {
		return cmp.Or(a.Time.Compare(b.Time), cmp.Compare(a.Instance, b.Instance))
	})
	return all[max(0, len(all)-which.Limit):], nil
}

// parse takes a line of Postgres, and leaves those of the operator.
func parse(line string) (engine.LogLine, bool) {
	var entry struct {
		TS     time.Time `json:"ts"`
		Logger string    `json:"logger"`
		Record struct {
			Severity    string `json:"error_severity"`
			Message     string `json:"message"`
			Detail      string `json:"detail"`
			Hint        string `json:"hint"`
			Query       string `json:"query"`
			Code        string `json:"sql_state_code"`
			User        string `json:"user_name"`
			Application string `json:"application_name"`
		} `json:"record"`
	}
	if json.Unmarshal([]byte(line), &entry) != nil || entry.Logger != "postgres" || entry.Record.Severity == "" {
		return engine.LogLine{}, false
	}
	r := entry.Record
	severity := strings.TrimRight(r.Severity, "12345")
	return engine.LogLine{Time: entry.TS, Severity: severity, Message: hush(r.Message), Detail: hush(r.Detail), Hint: r.Hint, Statement: hush(r.Query), Code: r.Code, User: r.User, Application: r.Application}, true
}
