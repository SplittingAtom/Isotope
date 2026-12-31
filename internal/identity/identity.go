// Package identity answers who a caller is and what they may do.
//
// Isotope has no users of its own. A Provider, of which Catalyst is the only one, says who a
// credential belongs to; the groups in its answer give the roles. Every failure to find out
// is a denial.
package identity

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrDenied means the credential is not one Isotope accepts. The reason is not told to
	// the caller.
	ErrDenied = errors.New("the credential is not valid; use a Catalyst sign-in, a Catalyst personal API key or an Isotope access token")
	// ErrUnavailable means nobody could say, which denies as well.
	ErrUnavailable = errors.New("sign-in cannot be checked because Catalyst did not answer; try again shortly")
)

// Person is somebody with an account at the provider.
type Person struct {
	// ID is stable; a name or an email may change.
	ID, Email, Name string
	// Groups by name.
	Groups []string
}

// Identity is what the provider says about a credential.
type Identity struct {
	Person Person
	// ReadOnly is set when the person consented to reading only.
	ReadOnly bool
	// Agent is the application that acts for the person, or empty for Isotope's own console and
	// for a key.
	Agent string
	// ExpiresAt is when the credential ends, or zero when the provider does not say.
	ExpiresAt time.Time
}

// Provider is the source of people and groups. Its errors are ErrDenied or ErrUnavailable,
// possibly wrapped, and never hold a credential.
type Provider interface {
	// Identify says who a credential belongs to.
	Identify(ctx context.Context, credential string) (Identity, error)
	// Lookup finds an active person by id. ErrDenied means they are deactivated or gone.
	Lookup(ctx context.Context, id string) (Person, error)
}

// Tokens are what the provider gives for one sign-in to the console.
type Tokens struct {
	Access, Refresh string
	ExpiresAt       time.Time
}

// SignIn is how the provider signs people in to the console. Its errors are those of Provider.
type SignIn interface {
	// SignInURL is where to send a browser. challenge is the PKCE challenge of the verifier that
	// Exchange gets later.
	SignInURL(state, challenge string) string
	// Issuer is what the provider calls itself when it sends a person back.
	Issuer() string
	Exchange(ctx context.Context, code, verifier string) (Tokens, error)
	// Refresh uses up the refresh token: using one twice ends the sign-in.
	Refresh(ctx context.Context, refreshToken string) (Tokens, error)
	Revoke(ctx context.Context, refreshToken string) error
}
