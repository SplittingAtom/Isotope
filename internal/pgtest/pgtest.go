// Package pgtest starts a real Postgres in Docker for a test.
package pgtest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const image = "docker.io/library/postgres:18-alpine"

// Start returns the connection string of a new, empty Postgres that lasts as long as the
// test. It fails, and does not skip, without Docker.
func Start(t *testing.T) string {
	t.Helper()
	return must(t)(start(t, "POSTGRES_HOST_AUTH_METHOD=trust", ""))
}

// StartWithPasswords is Start with a server that asks everybody for one.
func StartWithPasswords(t *testing.T) string {
	t.Helper()
	return must(t)(startWithPasswords(t))
}

func startWithPasswords(t *testing.T) (string, error) {
	t.Helper()
	return start(t, "POSTGRES_PASSWORD=root", ":root")
}

func must(t *testing.T) func(string, error) string {
	t.Helper()
	return func(connection string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return connection
	}
}

// start may run beside the test, for a controller that needs a server while the test may already be
// ending. So it returns its errors, and leaves it to the caller whether they fail the test.
func start(t *testing.T, access, password string) (string, error) {
	t.Helper()
	docker := func(args ...string) (string, error) {
		out, err := exec.Command("docker", args...).Output()
		if err != nil {
			return "", fmt.Errorf("docker %s: %w; these tests need Docker", args[0], err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	method := "trust"
	if password != "" {
		method = "scram-sha-256" // The image trusts this machine otherwise.
	}
	address, err := free(t.Context())
	if err != nil {
		return "", err
	}
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	// Reachable from this machine only, and gone after the test, so its password is no secret. It
	// uses this machine's network, because a browser drops all its requests when a container
	// brings a network interface of its own.
	id, err := docker("run", "-d", "--rm", "--tmpfs", "/var/lib/postgresql", "-e", access, "-e", "POSTGRES_INITDB_ARGS=--auth-host="+method, "--network", "host", image,
		"-c", "listen_addresses=127.0.0.1", "-c", "port="+port, "-c", "archive_mode=on", "-c", "archive_command=true", "-c", "shared_preload_libraries=pg_stat_statements") // As a database has it.
	if err != nil {
		return "", err
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", id).Run() })
	connection := "postgres://postgres" + password + "@" + address + "/postgres?sslmode=disable"

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for {
		// The image starts a temporary server first, which does not listen on TCP.
		if c, err := pgx.Connect(ctx, connection); err == nil {
			_ = c.Close(ctx)
			return connection, nil
		}
		select {
		case <-ctx.Done():
			if t.Context().Err() != nil {
				return "", errors.New("the test ended before Postgres had started")
			}
			return "", errors.New("Postgres did not start within 30 seconds") //nolint:staticcheck // It begins with a name.
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// free is an address of this machine that nobody listens on.
func free(ctx context.Context) (string, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	return listener.Addr().String(), listener.Close()
}
