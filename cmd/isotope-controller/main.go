// Command isotope-controller watches Isotope resources and runs Postgres through CloudNativePG.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/process"
	"github.com/splittingatom/isotope/internal/settings"
)

func main() {
	var options controller.Options
	external := postgres.External{Port: 443}
	var others postgres.Namespaces
	var certificates string
	var port int
	own := postgres.History{Instances: 2, Storage: resource.MustParse("5Gi")}
	var makeHistory, monitoring bool
	os.Exit(process.Main("isotope-controller", process.Binary{
		Flags: func(flags *flag.FlagSet) {
			flags.StringVar(&options.Namespace, "namespace", cmp.Or(os.Getenv("POD_NAMESPACE"), "isotope-system"), "namespace Isotope runs in")
			flags.StringVar(&options.DefaultProject, "default-project", "default", "project to create when there is none, or empty for none")
			flags.StringVar(&certificates, "admission-certificates", "", "folder with tls.crt and tls.key to serve the admission check with; without it the check is off")
			flags.IntVar(&port, "admission-port", 9443, "port of the admission check")
			flags.BoolVar(&makeHistory, "history-database", false, "make and keep the history database; without it, ISOTOPE_HISTORY_DATABASE_URL says where it is")
			number(flags, "history-instances", 1, &own.Instances, "servers of the history database")
			flags.StringVar(&own.StorageClass, "history-storage-class", "", "storage class of the history database, or empty for the cluster's default")
			flags.Func("history-storage", "storage of the history database (default 5Gi)", func(value string) (err error) {
				own.Storage, err = resource.ParseQuantity(value)
				return err
			})
			flags.StringVar(&external.Domain, "external-domain", "", "domain below which databases have a name outside the cluster, all of it leading to Traefik; empty to offer no access from outside")
			number(flags, "external-port", 1, &external.Port, "port that clients outside the cluster connect to")
			flags.StringVar(&external.EntryPoint, "external-entry-point", "websecure", "what Traefik calls that port")
			flags.StringVar(&external.Namespace, "external-namespace", "kube-system", "namespace that Traefik runs in")
			flags.StringVar(&others.Operator, "operator-namespace", "", "namespace that CloudNativePG runs in, or empty for Isotope's own")
			flags.StringVar(&others.Monitoring, "monitoring-namespace", "monitoring", "namespace of the Prometheus that scrapes databases")
			flags.BoolVar(&monitoring, "monitoring", false, "have the cluster's Prometheus scrape every database, by the resource types of the Prometheus Operator")
			flags.StringVar(&options.MetricsAddress, "metrics-address", "", "address to serve the controller's own metrics at, such as :8081; empty for nowhere")
			flags.Func("project-namespace-label", "label for the namespace of every project, as name=value; can be repeated", func(value string) error {
				name, is, ok := strings.Cut(value, "=")
				if !ok || name == "" {
					return errors.New("give a label such as example.com/monitoring=true")
				}
				if options.NamespaceLabels == nil {
					options.NamespaceLabels = map[string]string{}
				}
				options.NamespaceLabels[name] = is
				return nil
			})
			options.Limits = settings.Installed()
			limits := &options.Limits
			number(flags, "max-retention-days", 1, limits.MaxRetentionDays, "most days a database's backups can be kept, until an administrator sets it")
			number(flags, "max-upgrade-deferral-days", 0, limits.MaxUpgradeDeferralDays, "most days that a minor upgrade can be put off, until an administrator sets it")
			number(flags, "credential-hours", 1, limits.CredentialHours, "hours a person's credential lasts when they do not say, until an administrator sets it")
			number(flags, "max-credential-hours", 1, limits.MaxCredentialHours, "most hours a person's credential can last, until an administrator sets it")
			number(flags, "keep-audit-days", 1, limits.KeepAuditDays, "days that audit entries are kept, until an administrator sets it")
			number(flags, "keep-operations-days", 1, limits.KeepOperationsDays, "days that finished operations are kept, until an administrator sets it")
			number(flags, "keep-statements-days", 1, limits.KeepStatementsDays, "days that the record of SQL that people ran is kept, until an administrator sets it")
			number(flags, "sql-max-rows", 1, limits.SQLMaxRows, "most rows that SQL run through Isotope returns, until an administrator sets it")
			number(flags, "sql-timeout-seconds", 1, limits.SQLTimeoutSeconds, "seconds that SQL run through Isotope may take, until an administrator sets it")
			flags.BoolVar(&options.LogOperations, "log-operations", false, "write finished operations to the log too, for a log system to collect")
			for _, limit := range []struct {
				name, value string
				to          **resource.Quantity
			}{
				{"cpu", "8", &limits.DefaultQuota.CPU},
				{"memory", "16Gi", &limits.DefaultQuota.Memory},
				{"storage", "200Gi", &limits.DefaultQuota.Storage},
			} {
				quantity := resource.MustParse(limit.value)
				*limit.to = &quantity
				flags.Func("default-quota-"+limit.name, "limit of a project that sets none (default "+limit.value+")", func(value string) error {
					quantity, err := resource.ParseQuantity(value)
					if err != nil || quantity.Sign() < 0 {
						return errors.New("give an amount such as " + limit.value)
					}
					*limit.to = &quantity
					return nil
				})
			}
			databases := int32(10)
			limits.DefaultQuota.Databases = &databases
			number(flags, "default-quota-databases", 0, &databases, "limit of a project that sets none")
		},
		Setup: func(ctx context.Context, log *slog.Logger, _ *http.ServeMux) (process.Work, error) {
			options.Log = log
			if err := external.Check(); err != nil {
				return process.Work{}, err
			}
			cluster, err := ctrl.GetConfig()
			if err != nil {
				return process.Work{}, fmt.Errorf("no access to a Kubernetes cluster: %w", err)
			}
			pods, err := kubernetes.NewForConfig(cluster)
			if err != nil {
				return process.Work{}, err
			}
			others.Isotope, others.Operator = options.Namespace, cmp.Or(others.Operator, options.Namespace)
			with := []postgres.Option{postgres.WithExternal(external), postgres.WithNamespaces(others), postgres.WithLogs(postgres.PodLogs(pods))}
			if monitoring {
				with = append(with, postgres.WithMonitoring())
			}
			options.Engines = engine.NewSet(postgres.New(with...))
			var records *history.Store
			connection := os.Getenv("ISOTOPE_HISTORY_DATABASE_URL")
			if makeHistory {
				own.Namespace = options.Namespace
				if connection, err = ensure(ctx, log, own, cluster); err != nil {
					return process.Work{}, err
				}
			}
			if connection != "" {
				if records, err = history.New(ctx, connection); err != nil {
					return process.Work{}, err
				}
				options.History = records
			} else {
				log.Warn("no history of operations is kept, because ISOTOPE_HISTORY_DATABASE_URL is not set")
			}
			ready := func() bool { return true }
			if certificates != "" {
				options.Webhook = webhook.NewServer(webhook.Options{CertDir: certificates, Port: port})
				started := options.Webhook.StartedChecker()
				ready = func() bool { return started(nil) == nil }
			} else {
				log.Warn("the admission check is off, because --admission-certificates is not set")
			}
			manager, err := controller.New(cluster, options)
			if err != nil {
				return process.Work{}, err
			}
			return process.Work{Run: manager.Start, Ready: ready}, nil
		},
	}))
}

// ensure waits until the history database is there. In a new installation that takes as long as the
// operator needs to start and to make it.
func ensure(ctx context.Context, log *slog.Logger, own postgres.History, cluster *rest.Config) (string, error) {
	for {
		connection, err := own.Ensure(ctx, cluster)
		if err == nil || !errors.Is(err, postgres.ErrNotYet) {
			return connection, err
		}
		log.InfoContext(ctx, "waiting for the history database", "reason", err.Error())
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// number adds a flag for a whole number of at least least. The value is its default.
func number(flags *flag.FlagSet, name string, least int32, value *int32, usage string) {
	flags.Func(name, fmt.Sprintf("%s (default %d)", usage, *value), func(text string) error {
		n, err := strconv.ParseInt(text, 10, 32)
		if err != nil || n < int64(least) {
			return fmt.Errorf("give a whole number of at least %d", least)
		}
		*value = int32(n)
		return nil
	})
}
