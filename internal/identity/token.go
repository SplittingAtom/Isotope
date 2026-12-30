package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	tokenPrefix = "iso_at_"
	// MaxTokenLife is the longest an access token can last.
	MaxTokenLife = 365 * 24 * time.Hour
)

// ErrNoToken means the store has no such token.
var ErrNoToken = errors.New("no such access token")

// Token is an Isotope access token without the secret itself, which is shown once and kept
// nowhere.
type Token struct {
	ID       string
	PersonID string
	Name     string
	Limits   Limits

	CreatedAt, ExpiresAt time.Time
}

// TokenStore keeps access tokens by the hash of their secret.
type TokenStore interface {
	CreateToken(ctx context.Context, token Token, hash [sha256.Size]byte) error
	// TokenByHash returns ErrNoToken when there is none, or it was revoked.
	TokenByHash(ctx context.Context, hash [sha256.Size]byte) (Token, error)
	TokensOf(ctx context.Context, personID string) ([]Token, error)
	// RevokeToken returns ErrNoToken when the person has no such token.
	RevokeToken(ctx context.Context, personID, id string) error
}

// IssueToken makes an access token that can do no more than its limits and the person allow.
// It returns the secret, which cannot be had again.
func (a *Authenticator) IssueToken(ctx context.Context, by Principal, name string, target Target, readOnly bool, life time.Duration) (string, Token, error) {
	switch {
	case by.TokenID != "":
		return "", Token{}, errors.New("an access token cannot issue another; sign in to do that")
	case by.ReadOnly && !readOnly:
		return "", Token{}, errors.New("this sign-in is read-only, so it can issue only read-only tokens")
	case strings.TrimSpace(name) == "" || len(name) > 100:
		return "", Token{}, errors.New("a token needs a name of 1 to 100 characters")
	case life <= 0 || life > MaxTokenLife:
		return "", Token{}, fmt.Errorf("a token lasts more than 0 and at most %d days", MaxTokenLife/(24*time.Hour))
	case target.Project == "":
		return "", Token{}, errors.New("a token is limited to a project, or to one database in it")
	case !by.May(View, target):
		return "", Token{}, fmt.Errorf("you have no role in project %q", target.Project)
	}
	secret := tokenPrefix + rand.Text() + rand.Text()
	now := a.now().UTC().Truncate(time.Microsecond)
	token := Token{ID: rand.Text(), PersonID: by.Person.ID, Name: name, CreatedAt: now, ExpiresAt: now.Add(life),
		Limits: Limits{Project: target.Project, Database: target.Database, ReadOnly: readOnly}}
	if err := a.tokens.CreateToken(ctx, token, sha256.Sum256([]byte(secret))); err != nil {
		return "", Token{}, err
	}
	return secret, token, nil
}
