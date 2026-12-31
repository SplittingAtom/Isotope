// Command isoctl is an optional command-line client of Isotope's API. The console can do all of it.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/splittingatom/isotope/internal/isoctl"
	"github.com/splittingatom/isotope/internal/version"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(version.String("isoctl")) //nolint:forbidigo // It is what was asked for.
		return
	}
	os.Exit(isoctl.Program{In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Environment: os.Getenv, Run: psql}.Main(context.Background(), os.Args[1:]))
}

func psql(ctx context.Context, arguments, environment []string) error {
	// An interruption is for psql, which then ends a statement and not itself. Isotope is told
	// afterwards that the credential can go.
	signals := make(chan os.Signal, 8)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	command := exec.CommandContext(ctx, "psql", arguments...) //nolint:gosec // The arguments are those that the person gave.
	command.Env = append(os.Environ(), environment...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	for {
		select {
		case s := <-signals:
			if s != os.Interrupt { // The terminal sends that one to psql too.
				_ = command.Process.Signal(s)
			}
		case err := <-done:
			return err
		}
	}
}
