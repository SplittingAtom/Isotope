package identity_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/splittingatom/isotope/internal/history"
	. "github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/identity/catalysttest"
	"github.com/splittingatom/isotope/internal/pgtest"
)

type fixture struct {
	*Authenticator
	catalyst *catalysttest.Catalyst
	now      time.Time
}

func newFixture(t *testing.T, tokens TokenStore) *fixture {
	t.Helper()
	f := &fixture{catalyst: catalysttest.New(t), now: time.Now()}
	f.Authenticator = NewAuthenticator(f.catalyst.Provider(t), tokens)
	f.SetClock(func() time.Time { return f.now })
	f.catalyst.Set(func(c *catalysttest.Catalyst) {
		c.People["ada"] = &catalysttest.Person{ID: "ada", Email: "ada@example.com", Name: "Ada", Groups: []string{"Isotope Members", "Analysts"}}
		signIn := catalysttest.Credential{TokenType: "mcp_oauth", PersonID: "ada", Audience: catalysttest.Resource,
			ClientID: catalysttest.ConsoleClientID, OAuthScope: "read", Expires: f.now.Add(time.Hour).Unix()}
		c.Credentials["cmcp_at_ada"] = signIn
		signIn.ClientID = "https://agent.example.com/client"
		c.Credentials["agent-read"] = signIn
		signIn.OAuthScope = "read write"
		c.Credentials["agent-write"] = signIn
		signIn.Expires = f.now.Add(10 * time.Second).Unix()
		c.Credentials["ends-soon"] = signIn
		signIn.Audience = "https://other.example.com"
		c.Credentials["for-another-service"] = signIn
		c.Credentials["pk_live_ada"] = catalysttest.Credential{TokenType: "personal_key", PersonID: "ada"}
		c.Credentials["sk_live_robot"] = catalysttest.Credential{TokenType: "service_key"}
		c.Credentials["session"] = catalysttest.Credential{TokenType: "jwt", PersonID: "ada"}
		c.Credentials["internal"] = catalysttest.Credential{TokenType: "mcp_internal", PersonID: "ada"}
	})
	return f
}

func TestWhichCredentialsAreAccepted(t *testing.T) {
	f := newFixture(t, nil)
	for credential, readOnly := range map[string]bool{"cmcp_at_ada": false, "pk_live_ada": false, "agent-read": true, "agent-write": false} {
		p, err := f.Authenticate(t.Context(), credential)
		if err != nil {
			t.Errorf("%s: %v", credential, err)
			continue
		}
		if p.Person.ID != "ada" || strings.Join(p.Person.Groups, ",") != "Isotope Members,Analysts" || p.ReadOnly != readOnly {
			t.Errorf("%s: %+v", credential, p)
		}
	}
	for _, credential := range []string{"", "unknown", "sk_live_robot", "session", "internal", "for-another-service", strings.Repeat("x", 9000)} {
		if _, err := f.Authenticate(t.Context(), credential); !errors.Is(err, ErrDenied) {
			t.Errorf("%.20q: %v, want a denial", credential, err)
		}
	}
}

func TestADeactivatedPersonIsOutWithinTheCachePeriod(t *testing.T) {
	f := newFixture(t, nil)
	for range 3 {
		if _, err := f.Authenticate(t.Context(), "pk_live_ada"); err != nil {
			t.Fatal(err)
		}
	}
	if f.catalyst.Asked != 1 {
		t.Errorf("Catalyst was asked %d times, want 1", f.catalyst.Asked)
	}
	f.catalyst.Set(func(c *catalysttest.Catalyst) { c.People["ada"].Deactivated = true })
	f.now = f.now.Add(CacheLife)
	if _, err := f.Authenticate(t.Context(), "pk_live_ada"); !errors.Is(err, ErrDenied) {
		t.Errorf("after the cache period: %v", err)
	}
	// A refusal is not remembered.
	f.catalyst.Set(func(c *catalysttest.Catalyst) { c.People["ada"].Deactivated = false })
	if _, err := f.Authenticate(t.Context(), "pk_live_ada"); err != nil {
		t.Errorf("after coming back: %v", err)
	}
}

func TestTheCacheEndsWithTheCredential(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.Authenticate(t.Context(), "ends-soon"); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(11 * time.Second)
	if _, err := f.Authenticate(t.Context(), "ends-soon"); !errors.Is(err, ErrDenied) {
		t.Errorf("an expired sign-in: %v", err)
	}
}

func TestWithoutAnAnswerEverybodyIsDenied(t *testing.T) {
	for name, change := range map[string]func(*catalysttest.Catalyst){
		"down":            func(c *catalysttest.Catalyst) { c.Down = true },
		"unknown version": func(c *catalysttest.Catalyst) { c.Version = "2" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			f.catalyst.Set(change)
			if _, err := f.Authenticate(t.Context(), "pk_live_ada"); !errors.Is(err, ErrUnavailable) {
				t.Errorf("got %v", err)
			}
			if _, err := f.catalyst.Provider(t).Lookup(t.Context(), "ada"); !errors.Is(err, ErrUnavailable) {
				t.Errorf("lookup: %v", err)
			}
		})
	}
	gone, err := NewCatalyst(CatalystConfig{URL: "http://127.0.0.1:1", Resource: catalysttest.Resource, ConsoleClientID: "c", DirectoryKey: "hunter2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gone.Identify(t.Context(), "secret-credential"); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "secret") {
		t.Errorf("nothing listening: %v", err)
	}
}

func TestConfigurationIsChecked(t *testing.T) {
	good := CatalystConfig{URL: "https://catalyst.example.com", Resource: catalysttest.Resource, ConsoleClientID: "c", DirectoryKey: "k"}
	if _, err := NewCatalyst(good); err != nil {
		t.Error(err)
	}
	for name, change := range map[string]func(*CatalystConfig){
		"no address": func(c *CatalystConfig) { c.URL = "" }, "no scheme": func(c *CatalystConfig) { c.URL = "catalyst.example.com" },
		"password in it": func(c *CatalystConfig) { c.URL = "https://a:hunter2@example.com" }, "no resource": func(c *CatalystConfig) { c.Resource = "" },
		"no client": func(c *CatalystConfig) { c.ConsoleClientID = "" }, "no key": func(c *CatalystConfig) { c.DirectoryKey = "" },
	} {
		config := good
		change(&config)
		if _, err := NewCatalyst(config); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAccessTokens(t *testing.T) {
	store, err := history.Open(t.Context(), pgtest.Start(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	f := newFixture(t, store)
	ada, err := f.Authenticate(t.Context(), "pk_live_ada")
	if err != nil {
		t.Fatal(err)
	}
	notes := Target{Project: "apps", Groups: bindings, Database: "notes", CreatedBy: "ada"}
	secret, token, err := f.IssueToken(t.Context(), ada, "my agent", notes, false, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	use := func() (Principal, error) { return f.Authenticate(t.Context(), secret) }

	t.Run("carries the person, their groups now and its limits", func(t *testing.T) {
		p, err := use()
		if err != nil {
			t.Fatal(err)
		}
		if p.Person.ID != "ada" || p.TokenID != token.ID || p.Limits == nil || *p.Limits != (Limits{Project: "apps", Database: "notes"}) {
			t.Errorf("got %+v", p)
		}
		if !p.May(ManageDatabase, notes) {
			t.Error("it may not act on its own database")
		}
		other := notes
		other.Database = "shop"
		if p.May(View, other) || p.May(ManageDatabase, other) {
			t.Error("it may act on another database")
		}
	})
	t.Run("only a hash is stored", func(t *testing.T) {
		if got, err := store.TokenByHash(t.Context(), sha256.Sum256([]byte(secret))); err != nil || got.ID != token.ID || !got.ExpiresAt.Equal(token.ExpiresAt) {
			t.Errorf("by hash: %+v, %v", got, err)
		}
		tokens, err := store.TokensOf(t.Context(), "ada")
		if err != nil || len(tokens) != 1 || tokens[0].Name != "my agent" {
			t.Errorf("tokens %+v, %v", tokens, err)
		}
	})
	t.Run("one that was made up is denied", func(t *testing.T) {
		if _, err := f.Authenticate(t.Context(), "iso_at_made-up"); !errors.Is(err, ErrDenied) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("cannot issue another", func(t *testing.T) {
		p, err := use()
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.IssueToken(t.Context(), p, "wider", notes, false, time.Hour); err == nil {
			t.Error("it did")
		}
	})
	t.Run("what is refused", func(t *testing.T) {
		readOnly := ada
		readOnly.ReadOnly = true
		elsewhere := Target{Project: "bank"}
		for name, issue := range map[string]func() error{
			"wider than a read-only sign-in": func() error {
				_, _, err := f.IssueToken(t.Context(), readOnly, "a", notes, false, time.Hour)
				return err
			},
			"no role in the project": func() error { _, _, err := f.IssueToken(t.Context(), ada, "a", elsewhere, true, time.Hour); return err },
			"no project":             func() error { _, _, err := f.IssueToken(t.Context(), ada, "a", Target{}, true, time.Hour); return err },
			"no name":                func() error { _, _, err := f.IssueToken(t.Context(), ada, " ", notes, true, time.Hour); return err },
			"no end":                 func() error { _, _, err := f.IssueToken(t.Context(), ada, "a", notes, true, 0); return err },
			"too long": func() error {
				_, _, err := f.IssueToken(t.Context(), ada, "a", notes, true, MaxTokenLife+1)
				return err
			},
		} {
			if issue() == nil {
				t.Errorf("%s: it was issued", name)
			}
		}
	})
	t.Run("a group taken away narrows it", func(t *testing.T) {
		f.catalyst.Set(func(c *catalysttest.Catalyst) { c.People["ada"].Groups = []string{"Isotope Viewers"} })
		f.now = f.now.Add(CacheLife)
		p, err := use()
		if err != nil || p.May(ManageDatabase, notes) || !p.May(View, notes) {
			t.Errorf("%+v, %v", p, err)
		}
	})
	t.Run("ends when its person is deactivated, or unknown to Catalyst", func(t *testing.T) {
		f.catalyst.Set(func(c *catalysttest.Catalyst) { c.People["ada"].Deactivated = true })
		f.now = f.now.Add(CacheLife)
		if _, err := use(); !errors.Is(err, ErrDenied) {
			t.Errorf("deactivated: %v", err)
		}
		f.catalyst.Set(func(c *catalysttest.Catalyst) { ada := c.People["ada"]; delete(c.People, "ada"); c.People["x"] = ada })
		if _, err := use(); !errors.Is(err, ErrDenied) {
			t.Errorf("deleted: %v", err)
		}
		f.catalyst.Set(func(c *catalysttest.Catalyst) { c.People["ada"] = c.People["x"]; c.People["ada"].Deactivated = false })
	})
	t.Run("is denied while Catalyst is down", func(t *testing.T) {
		f.now = f.now.Add(CacheLife)
		f.catalyst.Set(func(c *catalysttest.Catalyst) { c.Down = true })
		if _, err := use(); !errors.Is(err, ErrUnavailable) {
			t.Errorf("got %v", err)
		}
		f.catalyst.Set(func(c *catalysttest.Catalyst) { c.Down = false })
	})
	t.Run("ends at once when revoked, and only by its person", func(t *testing.T) {
		if _, err := use(); err != nil {
			t.Fatal(err)
		}
		if err := store.RevokeToken(t.Context(), "bob", token.ID); !errors.Is(err, ErrNoToken) {
			t.Errorf("by somebody else: %v", err)
		}
		if err := store.RevokeToken(t.Context(), "ada", token.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := use(); !errors.Is(err, ErrDenied) {
			t.Errorf("after revoking: %v", err)
		}
	})
	t.Run("ends when it expires", func(t *testing.T) {
		secret, _, err := f.IssueToken(t.Context(), ada, "short", notes, true, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Authenticate(t.Context(), secret); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(time.Minute)
		if _, err := f.Authenticate(t.Context(), secret); !errors.Is(err, ErrDenied) {
			t.Errorf("got %v", err)
		}
	})
}

type brokenStore struct{ TokenStore }

func (brokenStore) TokenByHash(context.Context, [sha256.Size]byte) (Token, error) {
	return Token{}, errors.New("connection refused")
}

func TestRequire(t *testing.T) {
	f := newFixture(t, brokenStore{})
	var logged bytes.Buffer
	server := httptest.NewServer(f.Require(slog.New(slog.NewTextHandler(&logged, nil)), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := From(r.Context())
		_, _ = io.WriteString(w, p.Person.ID)
	})))
	defer server.Close()
	ask := func(header, value string) (int, string) {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if header != "" {
			r.Header.Set(header, value)
		}
		response, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, string(body)
	}
	for _, test := range []struct {
		header, value string
		status        int
		body          string
	}{
		{"Authorization", "Bearer cmcp_at_ada", 200, "ada"},
		{"X-API-Key", "pk_live_ada", 200, "ada"},
		{"", "", 401, "Catalyst personal API key"},
		{"X-API-Key", "sk_live_robot", 401, "unauthenticated"},
		{"Authorization", "Bearer iso_at_hunter2", 503, "access tokens cannot be checked"},
	} {
		if status, body := ask(test.header, test.value); status != test.status || !strings.Contains(body, test.body) {
			t.Errorf("%s %s: %d %s", test.header, test.value, status, body)
		}
	}
	f.catalyst.Set(func(c *catalysttest.Catalyst) { c.Down = true })
	f.now = f.now.Add(CacheLife)
	for _, value := range []string{"cmcp_at_ada", "pk_live_ada", "hunter2"} {
		if status, body := ask("X-API-Key", value); status != 503 || strings.Contains(body, value) {
			t.Errorf("with Catalyst down, %s: %d %s", value, status, body)
		}
	}
	for _, secret := range []string{"hunter2", "pk_live_ada", "cmcp_at_ada"} {
		if strings.Contains(logged.String(), secret) {
			t.Errorf("the log holds %q:\n%s", secret, logged.String())
		}
	}
}
