// Command isotope-mcp offers the API to agents as MCP tools.
package main

import (
	"cmp"
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"

	"github.com/splittingatom/isotope/internal/mcp"
	"github.com/splittingatom/isotope/internal/process"
)

func main() {
	options := mcp.Options{}
	os.Exit(process.Main("isotope-mcp", process.Binary{
		Flags: func(flags *flag.FlagSet) {
			flags.StringVar(&options.API, "api-url", cmp.Or(os.Getenv("ISOTOPE_API_URL"), "http://isotope-api"), "address of Isotope's API server")
			flags.BoolVar(&options.ReadOnly, "read-only", false, "refuse every tool that changes something")
		},
		Setup: func(_ context.Context, log *slog.Logger, mux *http.ServeMux) (process.Work, error) {
			options.Log = log
			handler, err := mcp.New(options)
			if err != nil {
				return process.Work{}, err
			}
			mux.Handle("/mcp", handler)
			return process.Work{}, nil
		},
	}))
}
