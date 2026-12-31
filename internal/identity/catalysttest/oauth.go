package catalysttest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/splittingatom/isotope/internal/identity"
)

// grant is a sign-in somebody agreed to.
type grant struct {
	personID, code, challenge string
	access, refresh           string
	// used are the refresh tokens that were replaced. One that comes back ends the grant.
	used map[string]bool
}

func (c *Catalyst) redirect() string { return c.Resource + identity.CallbackPath }

// authorize is Catalyst's page: it asks who somebody is, and whether they agree.
func (c *Catalyst) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != ConsoleClientID || q.Get("redirect_uri") != c.redirect() {
		http.Error(w, "this application is not registered", http.StatusBadRequest)
		return
	}
	back := url.Values{"iss": {c.URL}, "state": {q.Get("state")}}
	personID, refused := q.Get("person"), q.Get("refuse") != ""
	switch {
	case q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || q.Get("scope") != "read":
		back.Set("error", "invalid_request")
	case q.Get("resource") != c.Resource:
		back.Set("error", "invalid_target")
	case refused:
		back.Set("error", "access_denied")
	case c.People[personID] == nil || c.People[personID].Deactivated:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html lang="en"><title>Catalyst</title><h1>Sign in to Catalyst</h1><form>`)
		for name := range q {
			if name != "person" {
				_, _ = fmt.Fprintf(w, `<input type="hidden" name="%s" value="%s">`, html.EscapeString(name), html.EscapeString(q.Get(name)))
			}
		}
		_, _ = fmt.Fprint(w, `<label>Account <input name="person" autofocus></label> <button>Sign in</button> <button name="refuse" value="yes">Cancel</button></form></html>`)
		return
	default:
		g := &grant{personID: personID, code: rand.Text(), challenge: q.Get("code_challenge"), used: map[string]bool{}}
		c.grants = append(c.grants, g)
		back.Set("code", g.code)
	}
	http.Redirect(w, r, c.redirect()+"?"+back.Encode(), http.StatusFound)
}

func (c *Catalyst) token(w http.ResponseWriter, r *http.Request) {
	refuse := func(code string) { answer(w, http.StatusBadRequest, map[string]string{"error": code}) }
	if r.ParseForm() != nil || r.PostForm.Get("client_id") != ConsoleClientID {
		refuse("invalid_client")
		return
	}
	if r.PostForm.Get("resource") != c.Resource {
		refuse("invalid_target")
		return
	}
	var found *grant
	for _, g := range c.grants {
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if g.code != "" && g.code == r.PostForm.Get("code") && g.challenge == base64.RawURLEncoding.EncodeToString(sum[:]) && r.PostForm.Get("redirect_uri") == c.redirect() {
				g.code, found = "", g
			}
		case "refresh_token":
			sent := r.PostForm.Get("refresh_token")
			if g.used[sent] {
				c.end(g)
			} else if g.refresh != "" && g.refresh == sent {
				g.used[sent], found = true, g
				delete(c.Credentials, g.access)
			}
		}
	}
	if person := c.People[personOf(found)]; person == nil || person.Deactivated {
		refuse("invalid_grant")
		return
	}
	life := c.AccessLife
	if life == 0 {
		life = time.Hour
	}
	found.access, found.refresh = "cmcp_at_"+rand.Text(), "cmcp_rt_"+rand.Text()
	c.Credentials[found.access] = Credential{TokenType: "mcp_oauth", PersonID: found.personID, Audience: c.Resource, ClientID: ConsoleClientID, OAuthScope: "read", Expires: time.Now().Add(life).Unix()} //nolint:gosec // A type, and no credential.
	answer(w, http.StatusOK, map[string]any{"access_token": found.access, "refresh_token": found.refresh, "token_type": "Bearer", "expires_in": int(life.Seconds())})
}

func personOf(g *grant) string {
	if g == nil {
		return ""
	}
	return g.personID
}

func (c *Catalyst) end(g *grant) {
	delete(c.Credentials, g.access)
	g.refresh = ""
}

func (c *Catalyst) revoke(w http.ResponseWriter, r *http.Request) {
	if sent := r.PostFormValue("token"); sent != "" {
		for _, g := range c.grants {
			if g.refresh == sent {
				c.end(g)
			}
		}
	}
	w.WriteHeader(http.StatusOK)
}

// Grants is how many sign-ins have not ended.
func (c *Catalyst) Grants() (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, g := range c.grants {
		if g.refresh != "" {
			n++
		}
	}
	return n
}

// Client is Isotope's client for this Catalyst, for signing in too.
func (c *Catalyst) Client(t *testing.T) *identity.Catalyst {
	t.Helper()
	client, err := identity.NewCatalyst(identity.CatalystConfig{URL: c.URL, Resource: c.Resource, ConsoleClientID: ConsoleClientID, DirectoryKey: DirectoryKey})
	if err != nil {
		t.Fatal(err)
	}
	return client
}
