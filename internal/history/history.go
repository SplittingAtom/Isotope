// Package history is the control plane's own small Postgres. It keeps access tokens,
// audit entries, finished operations and sign-ins to the console. It never holds a secret that
// can be read with the database alone.
package history

import (
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/splittingatom/isotope/internal/identity"
)

//go:embed migrations/*.sql
var migrations embed.FS

// migrationLock is the advisory lock that lets one replica migrate at a time.
const migrationLock = 7_304_511

// connectWithin is how long one attempt to connect may take. Another one follows.
const connectWithin = 5 * time.Second

// Store is a connection to the history database.
type Store struct{ pool *pgxpool.Pool }

var _ identity.TokenStore = (*Store)(nil)

// Open connects and brings the schema up to date.
func Open(ctx context.Context, connection string) (*Store, error) {
	store, err := New(ctx, connection)
	if err != nil {
		return nil, err
	}
	if err := store.Migrate(ctx); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

// New returns a store that connects when it is used. Until Migrate has succeeded once, on any
// replica, what is asked of it fails.
func New(ctx context.Context, connection string) (*Store, error) {
	config, err := pgxpool.ParseConfig(connection)
	if err != nil {
		// The cause may quote the connection string, which holds a password.
		return nil, errors.New("the history database's connection string is not valid")
	}
	// While the database starts, or its standby takes over, the network may swallow an attempt. The
	// default would wait two minutes for it, and nothing can be changed meanwhile.
	config.ConnConfig.ConnectTimeout = connectWithin
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	return &Store{pool}, nil
}

// Migrate brings the schema up to date.
func (s *Store) Migrate(ctx context.Context) error {
	if err := migrate(ctx, s.pool); err != nil {
		return fmt.Errorf("migrating the history database: %w", err)
	}
	return nil
}

// Close ends the connections.
func (s *Store) Close() { s.pool.Close() }

// migrate applies the files that were not applied before, in the order of their names, all
// in one transaction.
func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())"); err != nil {
			return err
		}
		for _, file := range files {
			tag, err := tx.Exec(ctx, "INSERT INTO migrations (name) VALUES ($1) ON CONFLICT DO NOTHING", file)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			sql, err := migrations.ReadFile(file)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
		}
		return nil
	})
}

const tokenColumns = "id, person_id, name, project, database, read_only, created_at, expires_at" //nolint:gosec // Column names, not a credential.

func scanToken(row pgx.CollectableRow) (identity.Token, error) {
	var t identity.Token
	err := row.Scan(&t.ID, &t.PersonID, &t.Name, &t.Limits.Project, &t.Limits.Database, &t.Limits.ReadOnly, &t.CreatedAt, &t.ExpiresAt)
	return t, err
}

// CreateToken keeps a token under the hash of its secret.
func (s *Store) CreateToken(ctx context.Context, t identity.Token, hash [sha256.Size]byte) error {
	_, err := s.pool.Exec(ctx, "INSERT INTO access_tokens ("+tokenColumns+", secret_hash) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
		t.ID, t.PersonID, t.Name, t.Limits.Project, t.Limits.Database, t.Limits.ReadOnly, t.CreatedAt, t.ExpiresAt, hash[:])
	return err
}

// TokenByHash finds a token by the hash of its secret.
func (s *Store) TokenByHash(ctx context.Context, hash [sha256.Size]byte) (identity.Token, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+tokenColumns+" FROM access_tokens WHERE secret_hash = $1", hash[:])
	if err != nil {
		return identity.Token{}, err
	}
	t, err := pgx.CollectExactlyOneRow(rows, scanToken)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, identity.ErrNoToken
	}
	return t, err
}

// TokensOf lists a person's tokens, oldest first.
func (s *Store) TokensOf(ctx context.Context, personID string) ([]identity.Token, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+tokenColumns+" FROM access_tokens WHERE person_id = $1 ORDER BY created_at, id", personID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanToken)
}

// RevokeToken ends a token of a person.
func (s *Store) RevokeToken(ctx context.Context, personID, id string) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM access_tokens WHERE person_id = $1 AND id = $2", personID, id)
	if err == nil && tag.RowsAffected() == 0 {
		return identity.ErrNoToken
	}
	return err
}
