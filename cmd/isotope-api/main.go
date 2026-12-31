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

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/internal/api"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/process"
	"github.com/splittingatom/isotope/internal/signin"
)

// migrateAgain is how long to wait for the history database to answer.
const migrateAgain = 5 * time.Second

func main() {
	var namespace string
	var logAudit bool
	var credentialLife time.Duration
	catalyst := identity.CatalystConfig{}
	os.Exit(process.Main("isotope-api", process.Binary{
		Flags: func(flags *flag.FlagSet) {
			flags.StringVar(&namespace, "namespace", cmp.Or(os.Getenv("POD_NAMESPACE"), "isotope-system"), "namespace Isotope runs in")
			flags.BoolVar(&logAudit, "log-audit", false, "write audit entries to the log too, for a log system to collect")
			flags.DurationVar(&credentialLife, "credential-life", api.DefaultCredentialLife, "how long a person's credential lasts when they do not say")
			flags.StringVar(&catalyst.URL, "catalyst-url", os.Getenv("ISOTOPE_CATALYST_URL"), "address of Catalyst's API")
			flags.StringVar(&catalyst.PublicURL, "catalyst-public-url", os.Getenv("ISOTOPE_CATALYST_PUBLIC_URL"), "address at which a browser reaches Catalyst's API; left out, the same")
			flags.StringVar(&catalyst.Resource, "public-url", os.Getenv("ISOTOPE_PUBLIC_URL"), "Isotope's own address, as registered with Catalyst")
			flags.StringVar(&catalyst.ConsoleClientID, "console-client-id", os.Getenv("ISOTOPE_CONSOLE_CLIENT_ID"), "OAuth client the console signs people in with")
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
			authenticator := identity.NewAuthenticator(provider, store)
			signIn, err := signin.New(catalyst.Resource, provider, authenticator, store, log)
			if err != nil {
				return process.Work{}, err
			}
			api.Register(mux, api.Options{Client: kubernetes, Engines: engine.NewSet(postgres.New()), Namespace: namespace, Authenticator: authenticator, SignIn: signIn, Tokens: store, History: store, CredentialLife: credentialLife, LogAudit: logAudit, Log: log}) //nolint:contextcheck // Handlers get the context of their request.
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
