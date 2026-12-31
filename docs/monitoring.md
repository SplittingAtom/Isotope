# Monitoring

Isotope uses the cluster's own Prometheus and Grafana, and brings neither. It needs the Prometheus
Operator, and is switched on with the chart's `monitoring` values.

```yaml
monitoring:
  enabled: true
  prometheusURL: http://prometheus.example.com:9090
```

**What is scraped.** The controller makes a `PodMonitor` for every database, which goes when the
database does. It labels the namespaces of projects, so that a Prometheus that selects namespaces by
label finds them (`namespaceLabels`). Isotope's own namespace needs the same label, and is labelled by
whoever installs the chart.

**What the chart brings.** Two Grafana dashboards, one of the installation and one of a database, and
these alerts: a database is unreachable, failed over, uses over 80% of its storage or of its
connections, has a replica behind, has backups that fail, or an archive over 15 minutes behind.

**Backups that fail.** A backup does not always fail when the object store refuses it: it waits for
the log of the database, for as long as that takes. So the alert is on what Isotope knows,
`isotope_database_backups_failing`, which is 1 when the last backup failed *or* the log has not
reached the store for a minute. The database's page says the same in words.

**In Isotope.** Whoever may view a database reads its metrics, top queries and recent logs in the API
and through the MCP server. Metrics come from Prometheus, and without one Isotope says so. Top queries come
from `pg_stat_statements` and logs from the pods; both work without Prometheus.

**Logs.** Postgres writes JSON to the standard output of its pods, for the cluster's log system to
collect. Isotope shows what the pods still have, and is no archive. The text of statements that set a
password is left out.

**Inside the cluster**, the metrics ports (8081 of the controller, 9187 of a database) ask for no
password. They hold names and numbers, no data and no secrets.
