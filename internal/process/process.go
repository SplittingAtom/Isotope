// Package process is the part every Isotope binary has in common: the version
// command, structured logs, health endpoints and a clean shutdown.
package process

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/splittingatom/isotope/internal/version"
)

const shutdownTimeout = 10 * time.Second

// Main runs a binary and returns its exit code. register adds the binary's own
// routes; it may be nil.
func Main(name string, register func(*http.ServeMux)) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, name, os.Args[1:], os.Stdout, os.Stderr, register)
}

func run(ctx context.Context, name string, args []string, stdout, stderr io.Writer, register func(*http.ServeMux)) int {
	if len(args) == 1 && args[0] == "version" {
		_, _ = fmt.Fprintln(stdout, version.String(name))
		return 0
	}

	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	listen := flags.String("listen", ":8080", "address to serve on")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "%s: unknown command %q; the only command is \"version\", and with none the server starts\n", name, flags.Arg(0))
		return 2
	}

	log := slog.New(slog.NewJSONHandler(stderr, nil)).With("component", name)
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *listen)
	if err != nil {
		log.Error("cannot listen", "address", *listen, "error", err)
		return 1
	}
	log.Info("started", "version", version.Version, "commit", version.Commit, "address", listener.Addr().String())
	if err := serve(ctx, listener, newMux(register)); err != nil {
		log.Error("stopped", "error", err)
		return 1
	}
	log.Info("stopped")
	return 0
}

func newMux(register func(*http.ServeMux)) *http.ServeMux {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	}
	mux.HandleFunc("GET /healthz", ok)
	mux.HandleFunc("GET /readyz", ok)
	if register != nil {
		register(mux)
	}
	return mux
}

// serve answers requests until ctx ends, then lets those in flight finish.
func serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	// ctx has ended, so the shutdown needs a deadline of its own.
	deadline, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	return server.Shutdown(deadline)
}
