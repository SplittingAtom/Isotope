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

// Binary is what one binary adds to the common part. Every field may be left out.
type Binary struct {
	// Flags adds the binary's own flags.
	Flags func(*flag.FlagSet)
	// Setup runs after the flags are read and before anything is served. It may add routes.
	Setup func(context.Context, *slog.Logger, *http.ServeMux) (Work, error)
	// Check is what the command "check" does after the flags are read, instead of serving. It
	// returns what is missing.
	Check func(context.Context) []string
}

// Work is what a binary does besides answering requests.
type Work struct {
	// Run works until its context ends. When it returns before that, the process stops.
	Run func(context.Context) error
	// Ready says whether /readyz answers that the process is ready.
	Ready func() bool
}

// Main runs a binary and returns its exit code.
func Main(name string, binary Binary) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, name, os.Args[1:], os.Stdout, os.Stderr, binary)
}

func run(ctx context.Context, name string, args []string, stdout, stderr io.Writer, binary Binary) int {
	if len(args) == 1 && args[0] == "version" {
		_, _ = fmt.Fprintln(stdout, version.String(name))
		return 0
	}

	check := binary.Check != nil && len(args) > 0 && args[0] == "check"
	if check {
		args = args[1:]
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	listen := flags.String("listen", ":8080", "address to serve on")
	if binary.Flags != nil {
		binary.Flags(flags)
	}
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

	if check {
		// Plain text, because Helm shows it to the person who installs.
		missing := binary.Check(ctx)
		for _, what := range missing {
			_, _ = fmt.Fprintln(stdout, "- "+what)
		}
		if len(missing) > 0 {
			return 1
		}
		_, _ = fmt.Fprintln(stdout, "everything is there")
		return 0
	}

	log := slog.New(slog.NewJSONHandler(stderr, nil)).With("component", name)
	mux := http.NewServeMux()
	var work Work
	if binary.Setup != nil {
		var err error
		if work, err = binary.Setup(ctx, log, mux); err != nil {
			log.Error("cannot start", "error", err)
			return 1
		}
	}
	addHealth(mux, work.Ready)
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *listen)
	if err != nil {
		log.Error("cannot listen", "address", *listen, "error", err)
		return 1
	}
	log.Info("started", "version", version.Version, "commit", version.Commit, "address", listener.Addr().String())
	if err := runBoth(ctx, listener, mux, work.Run); err != nil {
		log.Error("stopped", "error", err)
		return 1
	}
	log.Info("stopped")
	return 0
}

// runBoth serves and works until ctx ends or either one fails, and then stops the other.
func runBoth(ctx context.Context, listener net.Listener, handler http.Handler, work func(context.Context) error) error {
	if work == nil {
		return serve(ctx, listener, handler)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	served := make(chan error, 1)
	go func() {
		defer cancel()
		served <- serve(ctx, listener, handler)
	}()
	err := work(ctx)
	if err == nil && ctx.Err() == nil {
		err = errors.New("the work ended by itself")
	}
	cancel()
	return errors.Join(err, <-served)
}

func addHealth(mux *http.ServeMux, ready func() bool) {
	answer := func(w http.ResponseWriter, status int, body string) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { answer(w, http.StatusOK, "ok\n") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if ready != nil && !ready() {
			answer(w, http.StatusServiceUnavailable, "not ready\n")
			return
		}
		answer(w, http.StatusOK, "ok\n")
	})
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
