// Package catalysttest is a stand-in for Catalyst in tests: introspection, the service
// directory and signing in, with the rules of their contracts (version 1) that Isotope depends on.
package catalysttest

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/splittingatom/isotope/internal/identity"
)

// Resource is the address Isotope is registered under, ConsoleClientID the console's client,
// and DirectoryKey the key of its service account.
const (
	Resource        = "https://isotope.example.com"
	ConsoleClientID = "cmcp_client_isotope"
	DirectoryKey    = "sk_live_directory"
)

// Person is somebody with an account.
type Person struct {
	ID, Email, Name string
	Groups          []string
	Deactivated     bool
}

// Credential is one Catalyst issued. TokenType is one of the contract's.
type Credential struct {
	TokenType, PersonID            string
	Audience, ClientID, OAuthScope string
	Expires                        int64
}

// Catalyst is the stand-in. Change it only through Set.
type Catalyst struct {
	URL string
	// Resource is Isotope's address, for a test that serves it at a real one.
	Resource string

	mu          sync.Mutex
	People      map[string]*Person
	Credentials map[string]Credential
	// Down makes every request fail. Version is what the answers claim to speak.
	Down    bool
	Version string
	// Asked counts requests.
	Asked int
	// AccessLife is how long the access token of a sign-in lasts; an hour if not set.
	AccessLife time.Duration
	grants     []*grant
}

// New starts a stand-in that lasts as long as the test.
func New(t *testing.T) *Catalyst {
	t.Helper()
	return NewAt(t, "127.0.0.1")
}

// NewAt starts one that listens on an address of this machine, for a cluster in Docker to reach.
func NewAt(t *testing.T, address string) *Catalyst {
	t.Helper()
	c := &Catalyst{Resource: Resource, People: map[string]*Person{}, Credentials: map[string]Credential{}, Version: "1"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/introspect", c.introspect)
	mux.HandleFunc("GET /auth/directory/people/{id}", c.lookup)
	mux.HandleFunc("GET /oauth/authorize", c.authorize)
	mux.HandleFunc("POST /oauth/token", c.token)
	mux.HandleFunc("POST /oauth/revoke", c.revoke)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort(address, "0"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.Asked++
		if c.Down {
			http.Error(w, "upstream error", http.StatusBadGateway)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	c.URL = server.URL
	return c
}

// Set changes the stand-in while it runs.
func (c *Catalyst) Set(change func(*Catalyst)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change(c)
}

// Provider returns Isotope's client for this Catalyst.
func (c *Catalyst) Provider(t *testing.T) identity.Provider {
	t.Helper()
	return c.Client(t)
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func groups(p *Person) []map[string]string {
	out := []map[string]string{}
	if !p.Deactivated {
		for _, name := range p.Groups {
			out = append(out, map[string]string{"id": "id-of-" + strings.ToLower(name), "name": name})
		}
	}
	return out
}

func (c *Catalyst) introspect(w http.ResponseWriter, r *http.Request) {
	var ask struct{ Token, Resource string }
	if json.NewDecoder(r.Body).Decode(&ask) != nil || ask.Token == "" {
		answer(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	credential, ok := c.Credentials[ask.Token]
	if ask.Token == DirectoryKey {
		credential, ok = Credential{TokenType: "service_key"}, true
	}
	service := credential.TokenType == "service_key"
	person := c.People[credential.PersonID]
	if !ok || !service && (person == nil || person.Deactivated) ||
		credential.TokenType == "mcp_oauth" && ask.Resource != credential.Audience {
		answer(w, http.StatusOK, map[string]bool{"active": false})
		return
	}
	body := map[string]any{"active": true, "ver": c.Version, "token_type": credential.TokenType, "is_super_admin": false}
	if service {
		body["sub"], body["principal_type"], body["email"], body["groups"] = "service-1", "service_account", "robot@service-account.local", []string{}
	} else {
		body["sub"], body["principal_type"], body["email"], body["display_name"], body["groups"] = person.ID, "user", person.Email, person.Name, groups(person)
	}
	if credential.Expires != 0 {
		body["exp"] = credential.Expires
	}
	if credential.TokenType == "mcp_oauth" {
		body["aud"], body["client_id"], body["oauth_scope"] = credential.Audience, credential.ClientID, credential.OAuthScope
	}
	answer(w, http.StatusOK, body)
}

func (c *Catalyst) lookup(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-API-Key") != DirectoryKey {
		answer(w, http.StatusForbidden, map[string]string{"detail": "not allowed"})
		return
	}
	person := c.People[r.PathValue("id")]
	if person == nil {
		answer(w, http.StatusNotFound, map[string]string{"detail": "not found"})
		return
	}
	answer(w, http.StatusOK, map[string]any{"ver": c.Version, "person": map[string]any{"id": person.ID, "display_name": person.Name,
		"email": person.Email, "active": !person.Deactivated, "groups": groups(person)}})
}
