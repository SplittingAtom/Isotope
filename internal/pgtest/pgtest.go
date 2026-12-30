// Package pgtest starts a real Postgres in Docker for a test.
package pgtest

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const image = "docker.io/library/postgres:18-alpine"

// Start returns the connection string of a new, empty Postgres that lasts as long as the
// test. It fails, and does not skip, without Docker.
func Start(t *testing.T) string { return start(t, "POSTGRES_HOST_AUTH_METHOD=trust", "") }

// StartWithPasswords is Start with a server that asks everybody for one.
func StartWithPasswords(t *testing.T) string { return start(t, "POSTGRES_PASSWORD=root", ":root") }

func start(t *testing.T, access, password string) string {
	t.Helper()
	docker := func(args ...string) string {
		out, err := exec.Command("docker", args...).Output()
		if err != nil {
			t.Fatalf("docker %s: %v; these tests need Docker", args[0], err)
		}
		return strings.TrimSpace(string(out))
	}
	// Reachable from this machine only, and gone after the test, so its password is no secret.
	id := docker("run", "-d", "--rm", "--tmpfs", "/var/lib/postgresql", "-e", access, "-p", "127.0.0.1::5432", image)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", id).Run() })
	connection := "postgres://postgres" + password + "@" + docker("port", id, "5432/tcp") + "/postgres?sslmode=disable"

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for {
		// The image starts a temporary server first, which does not listen on TCP.
		if c, err := pgx.Connect(ctx, connection); err == nil {
			_ = c.Close(ctx)
			return connection
		}
		select {
		case <-ctx.Done():
			t.Fatal("Postgres did not start within 30 seconds")
		case <-time.After(100 * time.Millisecond):
		}
	}
}
