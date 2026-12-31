// Command isotope-api is the REST API, the only writer of Isotope resources for users and agents.
package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	typed "k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/internal/api"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/process"
	"github.com/splittingatom/isotope/internal/prometheus"
	"github.com/splittingatom/isotope/internal/signin"
)

// migrateAgain is how long to wait for the history database to answer.
const migrateAgain = 5 * time.Second

func main() {
	var namespace, monitor string
	var logAudit, external bool
	catalyst := identity.CatalystConfig{}
	os.Exit(process.Main("isotope-api", process.Binary{
		Flags: func(flags *flag.FlagSet) {
			flags.StringVar(&namespace, "namespace", cmp.Or(os.Getenv("POD_NAMESPACE"), "isotope-system"), "namespace Isotope runs in")
			flags.BoolVar(&logAudit, "log-audit", false, "write audit entries to the log too, for a log system to collect")
			flags.BoolVar(&external, "external-access", false, "databases can be opened to addresses outside the cluster, because the controller has a domain for that")
			flags.StringVar(&monitor, "prometheus-url", "", "address of the cluster's Prometheus, such as http://prometheus.monitoring.svc:9090; empty for no metrics")
			flags.StringVar(&catalyst.URL, "catalyst-url", os.Getenv("ISOTOPE_CATALYST_URL"), "address of Catalyst's API")
			flags.StringVar(&catalyst.PublicURL, "catalyst-public-url", os.Getenv("ISOTOPE_CATALYST_PUBLIC_URL"), "address at which a browser reaches Catalyst's API; left out, the same")
			flags.StringVar(&catalyst.Resource, "public-url", os.Getenv("ISOTOPE_PUBLIC_URL"), "Isotope's own address, as registered with Catalyst")
			flags.StringVar(&catalyst.ConsoleClientID, "console-client-id", os.Getenv("ISOTOPE_CONSOLE_CLIENT_ID"), "OAuth client the console signs people in with")
		},
		// What the chart asks before it installs anything (R-PKG-3). The rest of the requirements the
		// chart sees by itself.
		Check: func(ctx context.Context) (missing []string) {
			catalyst.DirectoryKey = os.Getenv("ISOTOPE_CATALYST_DIRECTORY_KEY")
			provider, err := identity.NewCatalyst(catalyst)
			if err == nil {
				err = patiently(ctx, provider.Check)
			}
			if err != nil {
				missing = append(missing, fmt.Sprintf("Catalyst at %s, as catalyst.url and catalyst.directoryKeySecret say: %v", catalyst.URL, err))
			}
			metrics, err := prometheus.New(monitor)
			if err == nil {
				err = patiently(ctx, func(ctx context.Context) error {
					_, err := metrics.Now(ctx, "vector(1)")
					return err
				})
			}
			if err != nil {
				missing = append(missing, fmt.Sprintf("Prometheus at %s, as monitoring.prometheusURL says: %v", monitor, err))
			}
			return missing
		},
		Setup: func(ctx context.Context, log *slog.Logger, mux *http.ServeMux) (process.Work, error) {
			// Secrets come from the environment only, where a list of processes does not show them.
			catalyst.DirectoryKey = os.Getenv("ISOTOPE_CATALYST_DIRECTORY_KEY")
			provider, err := identity.NewCatalyst(catalyst)
			if err != nil {
				return process.Work{}, err
			}
			store, err := history.New(ctx, os.Getenv("ISOTOPE_HISTORY_DATABASE_URL"))
			if err != nil {
				return process.Work{}, err
			}
			cluster, err := ctrl.GetConfig()
			if err != nil {
				return process.Work{}, fmt.Errorf("no access to a Kubernetes cluster: %w", err)
			}
			scheme, err := api.Scheme()
			if err != nil {
				return process.Work{}, err
			}
			kubernetes, err := client.New(cluster, client.Options{Scheme: scheme})
			if err != nil {
				return process.Work{}, err
			}
			pods, err := typed.NewForConfig(cluster)
			if err != nil {
				return process.Work{}, err
			}
			var metrics *prometheus.Client
			if monitor != "" {
				if metrics, err = prometheus.New(monitor); err != nil {
					return process.Work{}, err
				}
			}
			authenticator := identity.NewAuthenticator(provider, store)
			signIn, err := signin.New(catalyst.Resource, provider, authenticator, store, log)
			if err != nil {
				return process.Work{}, err
			}
			api.Register(mux, api.Options{Client: kubernetes, Engines: engine.NewSet(postgres.New(postgres.WithLogs(postgres.PodLogs(pods)))), Namespace: namespace, Authenticator: authenticator, SignIn: signIn, Tokens: store, History: store, Prometheus: metrics, LogAudit: logAudit, ExternalAccess: external, Log: log}) //nolint:contextcheck // Handlers get the context of their request.
			return process.Work{Run: func(ctx context.Context) error {
				defer store.Close()
				// Without the history database nothing can be changed, and access tokens do not work.
				for ctx.Err() == nil {
					err := store.Migrate(ctx)
					if err == nil {
						break
					}
					log.WarnContext(ctx, "the history database cannot be used yet", "error", err)
					select {
					case <-ctx.Done():
					case <-time.After(migrateAgain):
					}
				}
				<-ctx.Done()
				return nil
			}}, nil
		},
	}))
}

// patiently tries a few times. The network of a pod that has just started may not be complete.
func patiently(ctx context.Context, try func(context.Context) error) (err error) {
	for range 5 {
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = try(attempt)
		cancel()
		if err == nil || ctx.Err() != nil {
			break
		}
		time.Sleep(2 * time.Second)
	}
	return err
}
