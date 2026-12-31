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
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/process"
)

func main() {
	options := controller.Options{Engines: engine.NewSet(postgres.New())}
	var certificates string
	var port int
	var credentialHours, deferralDays *int32
	os.Exit(process.Main("isotope-controller", process.Binary{
		Flags: func(flags *flag.FlagSet) {
			flags.StringVar(&options.Namespace, "namespace", cmp.Or(os.Getenv("POD_NAMESPACE"), "isotope-system"), "namespace Isotope runs in")
			flags.StringVar(&options.DefaultProject, "default-project", "default", "project to create when there is none, or empty for none")
			flags.StringVar(&certificates, "admission-certificates", "", "folder with tls.crt and tls.key to serve the admission check with; without it the check is off")
			flags.IntVar(&port, "admission-port", 9443, "port of the admission check")
			options.MaxRetentionDays = 35
			number(flags, "max-retention-days", 1, &options.MaxRetentionDays, "most days a database's backups can be kept")
			hours := int32(controller.DefaultMaxCredentialLife / time.Hour)
			number(flags, "max-credential-hours", 1, &hours, "most hours a person's credential can last")
			credentialHours = &hours
			days := int32(controller.DefaultMaxUpgradeDeferral / (24 * time.Hour))
			number(flags, "max-upgrade-deferral-days", 0, &days, "most days that a minor upgrade can be put off")
			deferralDays = &days
			options.AuditDays, options.OperationsDays = 730, 365
			number(flags, "keep-audit-days", 1, &options.AuditDays, "days that audit entries are kept")
			number(flags, "keep-operations-days", 1, &options.OperationsDays, "days that finished operations are kept")
			flags.BoolVar(&options.LogOperations, "log-operations", false, "write finished operations to the log too, for a log system to collect")
			for _, limit := range []struct {
				name, value string
				to          **resource.Quantity
			}{
				{"cpu", "8", &options.DefaultQuota.CPU},
				{"memory", "16Gi", &options.DefaultQuota.Memory},
				{"storage", "200Gi", &options.DefaultQuota.Storage},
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
			options.DefaultQuota.Databases = &databases
			number(flags, "default-quota-databases", 0, &databases, "limit of a project that sets none")
		},
		Setup: func(ctx context.Context, log *slog.Logger, _ *http.ServeMux) (process.Work, error) {
			options.Log = log
			options.MaxCredentialLife = time.Duration(*credentialHours) * time.Hour
			options.MaxUpgradeDeferral = max(time.Duration(*deferralDays)*24*time.Hour, time.Second)
			cluster, err := ctrl.GetConfig()
			if err != nil {
				return process.Work{}, fmt.Errorf("no access to a Kubernetes cluster: %w", err)
			}
			var records *history.Store
			if connection := os.Getenv("ISOTOPE_HISTORY_DATABASE_URL"); connection != "" {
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
