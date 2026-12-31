// Package signin signs people in to the console. They do that on Catalyst's own page; Isotope
// gets tokens, which stay on the server, and the browser gets a cookie that stands for them.
//
// The database has only a hash of the cookie, and the tokens encrypted with a key made from the
// cookie. Whoever reads the database can use neither, and there is no key to look after.
package signin

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/splittingatom/isotope/internal/identity"
)

const (
	// Base is where a browser starts and ends a sign-in.
	Base = "/api/auth/"
	// SignedOut is the console's page for who is not signed in. It takes a Problem.
	SignedOut = "/signed-out"

	// signInLife is how long a person has to come back from Catalyst.
	signInLife = 10 * time.Minute
	// idleLife is how long a session lasts when nobody uses it, and maxLife when somebody does.
	idleLife = 24 * time.Hour
	maxLife  = 30 * 24 * time.Hour
	// renewBefore is how long before its end an access token is replaced.
	renewBefore = time.Minute
	// renewTime is how long replacing one may take.
	renewTime = 15 * time.Second
)

// Problem is why a sign-in failed. The console says it in words.
type Problem string

const (
	// Expired means that it took too long, was used already or started in another browser.
	Expired Problem = "expired"
	// Cancelled means that the person said no.
	Cancelled Problem = "cancelled"
	// Unavailable means that Catalyst or the history database gave no usable answer.
	Unavailable Problem = "unavailable"
)

// ErrNoSession means that there is no such sign-in, or it has ended.
var ErrNoSession = errors.New("the session has ended")

// Session is a sign-in as it is stored.
type Session struct {
	// Sealed holds the tokens, encrypted.
	Sealed []byte
	// FreshUntil is when the access token ends.
	FreshUntil           time.Time
	CreatedAt, ExpiresAt time.Time
}

// Store keeps sessions by the hash of their cookie. What is not there, or has ended, is
// ErrNoSession.
type Store interface {
	CreateSession(ctx context.Context, id [sha256.Size]byte, session Session) error
	Session(ctx context.Context, id [sha256.Size]byte) (Session, error)
	// RenewSession lets one caller at a time replace a session, over all replicas.
	RenewSession(ctx context.Context, id [sha256.Size]byte, renew func(Session) (Session, error)) (Session, error)
	DeleteSession(ctx context.Context, id [sha256.Size]byte) error
}

// Service signs people in.
type Service struct {
	provider      identity.SignIn
	authenticator *identity.Authenticator
	store         Store
	log           *slog.Logger
	origins       *http.CrossOriginProtection
	secure        bool
	prefix        string
	now           func() time.Time
}

// New returns a Service for the console at publicURL.
func New(publicURL string, provider identity.SignIn, authenticator *identity.Authenticator, store Store, log *slog.Logger) (*Service, error) {
	address, err := url.Parse(publicURL)
	if err != nil {
		return nil, err
	}
	s := &Service{provider: provider, authenticator: authenticator, store: store, log: log, origins: http.NewCrossOriginProtection(), secure: address.Scheme == "https", now: time.Now}
	if s.secure {
		// A browser takes a cookie of this name only from this very host, over HTTPS.
		s.prefix = "__Host-"
	}
	// A proxy in front may have changed the host in the request.
	return s, s.origins.AddTrustedOrigin(address.Scheme + "://" + address.Host)
}

// started is what the browser keeps while the person is at Catalyst.
type started struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	To       string `json:"t"`
}

func (s *Service) sessionCookie() string { return s.prefix + "isotope" }

// startedCookie has a name for each sign-in, so that two tabs do not get in each other's way.
func (s *Service) startedCookie(state string) string {
	return s.prefix + "isotope-sign-in-" + state[:min(len(state), 8)]
}

func (s *Service) set(w http.ResponseWriter, name, value string, life time.Duration) {
	cookie := &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: int(life.Seconds()), HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode} //nolint:gosec // Secure is off only where Isotope's address is not HTTPS.
	if value == "" {
		cookie.MaxAge = -1
	}
	http.SetCookie(w, cookie)
}

// Handler serves what is under Base.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+Base+"sign-in", s.start)
	mux.HandleFunc("GET "+identity.CallbackPath, func(w http.ResponseWriter, r *http.Request) {
		to, problem := s.finish(w, r)
		if problem != "" {
			to = SignedOut + "?problem=" + string(problem)
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	})
	mux.HandleFunc("POST "+Base+"sign-out", s.signOut)
	return s.origins.Handler(mux)
}

func (s *Service) start(w http.ResponseWriter, r *http.Request) {
	begun := started{State: rand.Text(), Verifier: rand.Text() + rand.Text(), To: within(r.URL.Query().Get("to"))}
	value, err := json.Marshal(begun)
	if err != nil {
		identity.Refuse(w, http.StatusInternalServerError, "internal", errors.New("the sign-in could not be started"))
		return
	}
	s.set(w, s.startedCookie(begun.State), base64.RawURLEncoding.EncodeToString(value), signInLife)
	challenge := sha256.Sum256([]byte(begun.Verifier))
	http.Redirect(w, r, s.provider.SignInURL(begun.State, base64.RawURLEncoding.EncodeToString(challenge[:])), http.StatusSeeOther)
}

// within returns an address of the console: to, or the start page when it is anything else.
func within(to string) string {
	const start = "/"
	if len(to) > 1000 || !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.HasPrefix(to, "/api/") || strings.HasPrefix(to, SignedOut) ||
		strings.ContainsFunc(to, func(r rune) bool { return r <= ' ' || r == 0x7f || r == '\\' }) {
		return start
	}
	if address, err := url.Parse(to); err != nil || address.Host != "" || address.Scheme != "" {
		return start
	}
	return to
}

// finish ends the sign-in a browser comes back from. It returns where to go.
func (s *Service) finish(w http.ResponseWriter, r *http.Request) (string, Problem) {
	ctx, back := r.Context(), r.URL.Query()
	var begun started
	name := s.startedCookie(back.Get("state"))
	cookie, err := r.Cookie(name)
	if err != nil {
		return "", Expired
	}
	s.set(w, name, "", 0)
	value, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || json.Unmarshal(value, &begun) != nil || begun.State == "" || begun.State != back.Get("state") {
		return "", Expired
	}
	if back.Get("iss") != s.provider.Issuer() {
		s.log.WarnContext(ctx, "a sign-in came back from somebody else than Catalyst; is its public address right?")
		return "", Unavailable
	}
	switch code := back.Get("error"); code {
	case "":
	case "access_denied":
		return "", Cancelled
	default:
		s.log.WarnContext(ctx, "Catalyst did not start a sign-in; check how Isotope is registered there", "code", code[:min(len(code), 60)])
		return "", Unavailable
	}
	tokens, err := s.provider.Exchange(ctx, back.Get("code"), begun.Verifier)
	if err == nil {
		// Without this check a token that the API refuses would send the browser round in circles.
		_, err = s.authenticator.Authenticate(ctx, tokens.Access)
	}
	if err == nil {
		err = s.open(ctx, w, tokens)
	}
	if err != nil {
		s.log.WarnContext(ctx, "a sign-in could not be finished", "error", err)
		if errors.Is(err, identity.ErrDenied) {
			return "", Expired
		}
		return "", Unavailable
	}
	return within(begun.To), "" // The browser had it, so it is checked again.
}

func (s *Service) open(ctx context.Context, w http.ResponseWriter, tokens identity.Tokens) error {
	cookie, now := rand.Text()+rand.Text(), s.now()
	sealed, err := seal(cookie, tokens)
	if err != nil {
		return err
	}
	if err := s.store.CreateSession(ctx, sha256.Sum256([]byte(cookie)), Session{Sealed: sealed, FreshUntil: tokens.ExpiresAt, CreatedAt: now, ExpiresAt: now.Add(idleLife)}); err != nil {
		return err
	}
	s.set(w, s.sessionCookie(), cookie, maxLife)
	return nil
}

func (s *Service) signOut(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(s.sessionCookie()); err == nil {
		ctx, id := r.Context(), sha256.Sum256([]byte(cookie.Value))
		session, err := s.store.Session(ctx, id)
		if err == nil {
			err = s.store.DeleteSession(ctx, id)
		}
		if err != nil && !errors.Is(err, ErrNoSession) {
			s.log.WarnContext(ctx, "a session could not be ended", "error", err)
			identity.Refuse(w, http.StatusServiceUnavailable, "unavailable", errors.New("signing out is not possible right now; try again shortly"))
			return
		}
		if tokens, unsealed := unseal(cookie.Value, session.Sealed); unsealed == nil {
			if err := s.provider.Revoke(ctx, tokens.Refresh); err != nil {
				// The person is out of Isotope all the same.
				s.log.WarnContext(ctx, "a sign-in could not be ended at Catalyst", "error", err)
			}
		}
	}
	s.set(w, s.sessionCookie(), "", 0)
	w.WriteHeader(http.StatusNoContent)
}

// Wrap gives a request with the cookie of a session, and no credential, the credential of its
// person. Who may call is still for next to say.
func (s *Service) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(s.sessionCookie())
		if err != nil || r.Header.Get("Authorization") != "" || r.Header.Get("X-API-Key") != "" {
			next.ServeHTTP(w, r)
			return
		}
		// A browser sends the cookie whoever wrote the page.
		if err := s.origins.Check(r); err != nil {
			identity.Refuse(w, http.StatusForbidden, "forbidden", errors.New("this request comes from a page of another site; use the console"))
			return
		}
		ctx := r.Context()
		access, err := s.access(ctx, cookie.Value)
		r = r.Clone(ctx)
		r.Header.Del("Cookie")
		switch {
		case err == nil:
			r.Header.Set("Authorization", "Bearer "+access)
		case errors.Is(err, ErrNoSession): // next refuses it, as one without a credential.
			s.set(w, s.sessionCookie(), "", 0)
		default:
			s.log.WarnContext(ctx, "a session could not be checked", "error", err)
			w.Header().Set("Retry-After", "5")
			identity.Refuse(w, http.StatusServiceUnavailable, "identity_unavailable", errors.New("your sign-in cannot be checked right now; try again shortly"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// access returns the access token of a session, a new one when it is about to end.
func (s *Service) access(ctx context.Context, cookie string) (string, error) {
	id := sha256.Sum256([]byte(cookie))
	session, err := s.store.Session(ctx, id)
	if err != nil {
		return "", err
	}
	if !s.fresh(session) {
		// Not cut short when the browser goes away: a refresh token that was used and not
		// replaced ends the sign-in.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), renewTime)
		defer cancel()
		session, err = s.store.RenewSession(ctx, id, func(session Session) (Session, error) {
			if s.fresh(session) {
				return session, nil // Another request was first.
			}
			tokens, err := unseal(cookie, session.Sealed)
			if err != nil {
				return session, err
			}
			if tokens, err = s.provider.Refresh(ctx, tokens.Refresh); err != nil {
				return session, err
			}
			session.Sealed, err = seal(cookie, tokens)
			session.FreshUntil, session.ExpiresAt = tokens.ExpiresAt, s.now().Add(idleLife)
			if end := session.CreatedAt.Add(maxLife); session.ExpiresAt.After(end) {
				session.ExpiresAt = end
			}
			return session, err
		})
		if errors.Is(err, identity.ErrDenied) {
			return "", errors.Join(ErrNoSession, s.store.DeleteSession(ctx, id))
		}
		if err != nil {
			return "", err
		}
	}
	tokens, err := unseal(cookie, session.Sealed)
	return tokens.Access, err
}

func (s *Service) fresh(session Session) bool {
	return s.now().Add(renewBefore).Before(session.FreshUntil)
}

func sealer(cookie string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, []byte(cookie), nil, "isotope session tokens", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func seal(cookie string, tokens identity.Tokens) ([]byte, error) {
	aead, err := sealer(cookie)
	if err != nil {
		return nil, err
	}
	text, err := json.Marshal(tokens) //nolint:gosec // It is encrypted in the next line.
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, text, nil), nil //nolint:gosec // This cipher makes its own random nonce, and wants none.
}

func unseal(cookie string, sealed []byte) (tokens identity.Tokens, err error) {
	aead, err := sealer(cookie)
	if err != nil {
		return tokens, err
	}
	text, err := aead.Open(nil, nil, sealed, nil)
	if err != nil {
		return tokens, errors.New("the tokens of a session cannot be read")
	}
	return tokens, json.Unmarshal(text, &tokens)
}
