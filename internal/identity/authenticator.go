package identity

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	// cacheLife is how long an answer of the provider is reused, and so the longest that
	// Isotope adds to a deactivation. Catalyst asks for 25 seconds or less for sign-ins.
	cacheLife = 25 * time.Second
	cacheSize = 10_000
)

// Authenticator turns a credential into a Principal.
type Authenticator struct {
	provider Provider
	tokens   TokenStore
	now      func() time.Time

	identities cache[Identity]
	people     cache[Person]
}

// NewAuthenticator returns one that asks provider, and keeps access tokens in tokens.
func NewAuthenticator(provider Provider, tokens TokenStore) *Authenticator {
	return &Authenticator{provider: provider, tokens: tokens, now: time.Now}
}

// Authenticate says who is calling. Its error is ErrDenied or ErrUnavailable, possibly
// wrapped, and never holds the credential.
func (a *Authenticator) Authenticate(ctx context.Context, credential string) (Principal, error) {
	if strings.HasPrefix(credential, tokenPrefix) {
		return a.byToken(ctx, credential)
	}
	key, now := sha256.Sum256([]byte(credential)), a.now()
	identity, ok := a.identities.get(key, now)
	if !ok {
		var err error
		if identity, err = a.provider.Identify(ctx, credential); err != nil {
			return Principal{}, err
		}
		until := now.Add(cacheLife)
		if !identity.ExpiresAt.IsZero() && identity.ExpiresAt.Before(until) {
			until = identity.ExpiresAt
		}
		if !until.After(now) {
			return Principal{}, ErrDenied
		}
		a.identities.put(key, identity, now, until)
	}
	return Principal{Person: identity.Person, ReadOnly: identity.ReadOnly, Agent: identity.Agent}, nil
}

// byToken reads the token on every use, so a revoked one ends at once, and asks the provider
// whether its person is still active and which groups they are in now.
func (a *Authenticator) byToken(ctx context.Context, secret string) (Principal, error) {
	token, err := a.tokens.TokenByHash(ctx, sha256.Sum256([]byte(secret)))
	if errors.Is(err, ErrNoToken) {
		return Principal{}, ErrDenied
	}
	if err != nil {
		return Principal{}, errors.Join(ErrTokensUnavailable, err)
	}
	now := a.now()
	if !now.Before(token.ExpiresAt) {
		return Principal{}, ErrDenied
	}
	key := sha256.Sum256([]byte(token.PersonID))
	person, ok := a.people.get(key, now)
	if !ok {
		if person, err = a.provider.Lookup(ctx, token.PersonID); err != nil {
			return Principal{}, err
		}
		a.people.put(key, person, now, now.Add(cacheLife))
	}
	limits := token.Limits
	return Principal{Person: person, TokenID: token.ID, Limits: &limits, Agent: token.Name}, nil
}

// ErrTokensUnavailable means the access tokens could not be read, which denies.
var ErrTokensUnavailable = errors.New("access tokens cannot be checked right now; try again shortly")

// cache holds answers that let somebody in, by the hash of what was asked. A refusal or a
// fault is never kept.
type cache[V any] struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]cached[V]
}

type cached[V any] struct {
	value V
	until time.Time
}

func (c *cache[V]) get(key [sha256.Size]byte, now time.Time) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || !now.Before(entry.until) {
		var none V
		return none, false
	}
	return entry.value, true
}

func (c *cache[V]) put(key [sha256.Size]byte, value V, now, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[[sha256.Size]byte]cached[V]{}
	}
	if len(c.entries) >= cacheSize {
		for k, entry := range c.entries {
			if !now.Before(entry.until) {
				delete(c.entries, k)
			}
		}
	}
	if len(c.entries) >= cacheSize {
		clear(c.entries)
	}
	c.entries[key] = cached[V]{value, until}
}
