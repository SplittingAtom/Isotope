package history

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/splittingatom/isotope/internal/signin"
)

var _ signin.Store = (*Store)(nil)

const sessionColumns = "sealed, fresh_until, created_at, expires_at"

func scanSession(row pgx.CollectableRow) (signin.Session, error) {
	var s signin.Session
	err := row.Scan(&s.Sealed, &s.FreshUntil, &s.CreatedAt, &s.ExpiresAt)
	return s, err
}

// CreateSession keeps a sign-in, and drops those that have ended.
func (s *Store) CreateSession(ctx context.Context, id [sha256.Size]byte, session signin.Session) error {
	if _, err := s.pool.Exec(ctx, "DELETE FROM sessions WHERE expires_at <= $1", time.Now()); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, "INSERT INTO sessions (id_hash, "+sessionColumns+") VALUES ($1, $2, $3, $4, $5)", id[:], session.Sealed, session.FreshUntil, session.CreatedAt, session.ExpiresAt)
	return err
}

// Session finds a sign-in that has not ended.
func (s *Store) Session(ctx context.Context, id [sha256.Size]byte) (signin.Session, error) {
	return session(ctx, s.pool, id, "")
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func session(ctx context.Context, from querier, id [sha256.Size]byte, lock string) (signin.Session, error) {
	rows, err := from.Query(ctx, "SELECT "+sessionColumns+" FROM sessions WHERE id_hash = $1 AND expires_at > $2 "+lock, id[:], time.Now())
	if err != nil {
		return signin.Session{}, err
	}
	found, err := pgx.CollectExactlyOneRow(rows, scanSession)
	if errors.Is(err, pgx.ErrNoRows) {
		return found, signin.ErrNoSession
	}
	return found, err
}

// RenewSession replaces a sign-in by what renew makes of it. No other replica renews it at the
// same time.
func (s *Store) RenewSession(ctx context.Context, id [sha256.Size]byte, renew func(signin.Session) (signin.Session, error)) (signin.Session, error) {
	var renewed signin.Session
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		now, err := session(ctx, tx, id, "FOR UPDATE")
		if err != nil {
			return err
		}
		if renewed, err = renew(now); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE sessions SET sealed = $2, fresh_until = $3, expires_at = $4 WHERE id_hash = $1", id[:], renewed.Sealed, renewed.FreshUntil, renewed.ExpiresAt)
		return err
	})
	return renewed, err
}

// DeleteSession ends a sign-in. One that is not there has ended already.
func (s *Store) DeleteSession(ctx context.Context, id [sha256.Size]byte) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM sessions WHERE id_hash = $1", id[:])
	return err
}
