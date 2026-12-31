package signin_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/identity/catalysttest"
	"github.com/splittingatom/isotope/internal/pgtest"
	"github.com/splittingatom/isotope/internal/signin"
)

// site is Isotope with two replicas, which answer in turn, and a browser.
type site struct {
	*catalysttest.Catalyst
	url, database string
	browser       *http.Client
	log           *bytes.Buffer
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{Catalyst: catalysttest.New(t), database: pgtest.Start(t), log: &bytes.Buffer{}}
	var mu sync.Mutex
	var replicas []http.Handler
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		next := replicas[0]
		replicas = append(replicas[1:], next)
		mu.Unlock()
		next.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	s.url = server.URL
	s.Set(func(c *catalysttest.Catalyst) {
		c.Resource = s.url
		c.People["ada"] = &catalysttest.Person{ID: "ada", Name: "Ada", Email: "ada@example.com"}
	})
	log := slog.New(slog.NewTextHandler(s.log, nil))
	for range 2 {
		store, err := history.Open(t.Context(), s.database)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(store.Close)
		client := s.Client(t)
		authenticator := identity.NewAuthenticator(client, store)
		service, err := signin.New(s.url, client, authenticator, store, log)
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		mux.Handle(signin.Base, service.Handler())
		mux.Handle("/api/v1/me", service.Wrap(authenticator.Require(log, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			who, _ := identity.From(r.Context())
			_, _ = io.WriteString(w, who.Person.Name+who.Agent)
			if r.Header.Get("Cookie") != "" {
				t.Error("the cookie went further than it has to")
			}
		}))))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "page "+r.URL.String()) })
		replicas = append(replicas, mux)
	}
	s.browser = newBrowser(t)
	return s
}

func newBrowser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar}
}

// ask sends a request as the browser does, and returns the status, the text and where it ended.
func (s *site) ask(t *testing.T, method, address string, headers ...string) (int, string, *url.URL) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	response, err := s.browser.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	text, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(text), response.Request.URL
}

func (s *site) me(t *testing.T, want int) {
	t.Helper()
	if status, text, _ := s.ask(t, "GET", s.url+"/api/v1/me"); status != want || want == 200 && text != "Ada" {
		t.Errorf("who am I: %d %s; want %d", status, text, want)
	}
}

// signIn goes to Catalyst, signs in there and returns the page it ends on.
func (s *site) signIn(t *testing.T, to string) string {
	t.Helper()
	_, text, at := s.ask(t, "GET", s.url+"/api/auth/sign-in?to="+url.QueryEscape(to))
	if !strings.Contains(text, "Sign in to Catalyst") {
		t.Fatalf("not Catalyst's page: %s %s", at, text)
	}
	_, text, _ = s.ask(t, "GET", at.String()+"&person=ada")
	return text
}

func TestSigningInAndOut(t *testing.T) {
	s := newSite(t)
	s.me(t, 401)
	if at := s.signIn(t, "/projects/shop?tab=1"); at != "page /projects/shop?tab=1" {
		t.Errorf("ended at %s", at)
	}
	s.me(t, 200)

	t.Run("what is stored is of no use to who reads it", func(t *testing.T) {
		home, _ := url.Parse(s.url)
		var cookie string
		for _, c := range s.browser.Jar.Cookies(home) {
			if c.Name != "isotope" {
				t.Errorf("the cookie %s was left", c.Name)
			}
			cookie = c.Value
		}
		conn, err := pgx.Connect(t.Context(), s.database)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(t.Context()) }()
		var row, sealed string
		if err := conn.QueryRow(t.Context(), "SELECT sessions::text, encode(sealed, 'escape') FROM sessions").Scan(&row, &sealed); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{row, sealed, s.log.String()} {
			if strings.Contains(text, "cmcp_") || strings.Contains(text, cookie) {
				t.Errorf("a secret in %s", text)
			}
		}
	})

	t.Run("a page of another site can neither change something nor sign out", func(t *testing.T) {
		for _, headers := range [][]string{{"Sec-Fetch-Site", "cross-site"}, {"Origin", "https://evil.example.com"}} {
			for _, path := range []string{"/api/v1/me", "/api/auth/sign-out"} {
				if status, text, _ := s.ask(t, "POST", s.url+path, headers...); status != 403 {
					t.Errorf("%s with %v: %d %s", path, headers, status, text)
				}
			}
		}
		s.me(t, 200)
		if status, _, _ := s.ask(t, "POST", s.url+"/api/v1/me", "Sec-Fetch-Site", "same-origin"); status != 200 {
			t.Errorf("the console itself: %d", status)
		}
	})

	t.Run("a credential goes before the cookie", func(t *testing.T) {
		if status, _, _ := s.ask(t, "GET", s.url+"/api/v1/me", "Authorization", "Bearer nonsense"); status != 401 {
			t.Errorf("%d", status)
		}
	})

	t.Run("signing out ends it here and at Catalyst", func(t *testing.T) {
		if status, text, _ := s.ask(t, "POST", s.url+"/api/auth/sign-out"); status != 204 {
			t.Fatalf("%d %s", status, text)
		}
		s.me(t, 401)
		if n := s.Grants(); n != 0 {
			t.Errorf("%d sign-ins left at Catalyst", n)
		}
	})
}

func TestTheAccessTokenIsRenewedOnceForAllReplicas(t *testing.T) {
	s := newSite(t)
	s.Set(func(c *catalysttest.Catalyst) { c.AccessLife = 30 * time.Second }) // Always about to end.
	s.signIn(t, "/")
	s.Set(func(c *catalysttest.Catalyst) { c.AccessLife = time.Hour })
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() { s.me(t, 200) })
	}
	all.Wait()
	if n := s.Grants(); n != 1 {
		t.Errorf("%d sign-ins at Catalyst; a refresh token was used twice", n)
	}

	s.Set(func(c *catalysttest.Catalyst) { c.AccessLife = 30 * time.Second })
	s.browser = newBrowser(t)
	s.signIn(t, "/")
	s.Set(func(c *catalysttest.Catalyst) { c.Down = true })
	s.me(t, 503)
	s.Set(func(c *catalysttest.Catalyst) { c.Down = false; c.People["ada"].Deactivated = true })
	s.me(t, 401)
}

func TestSignInsThatFail(t *testing.T) {
	s := newSite(t)
	start := func() string {
		_, _, at := s.ask(t, "GET", s.url+"/api/auth/sign-in")
		return at.String()
	}
	expect := func(what, address, problem string) {
		t.Helper()
		if _, _, at := s.ask(t, "GET", address); at.Path != "/signed-out" || at.Query().Get("problem") != problem {
			t.Errorf("%s: ended at %s; want %s", what, at, problem)
		}
		s.me(t, 401)
	}
	expect("the person says no", start()+"&refuse=yes", "cancelled")
	expect("nobody started it", s.url+"/api/auth/callback?code=x&state=y&iss="+url.QueryEscape(s.URL), "expired")
	expect("no state", s.url+"/api/auth/callback", "expired")

	at := start()
	s.browser = newBrowser(t)
	expect("it comes back in another browser", at+"&person=ada", "expired")

	state := func(address string) string { u, _ := url.Parse(address); return u.Query().Get("state") }
	expect("somebody else answers", s.url+"/api/auth/callback?code=x&iss=https%3A%2F%2Fevil.example.com&state="+state(start()), "unavailable")
	expect("a code that was not given", s.url+"/api/auth/callback?code=x&iss="+url.QueryEscape(s.URL)+"&state="+state(start()), "expired")
	at = start()
	s.Set(func(c *catalysttest.Catalyst) { c.Resource = "https://other.example.com" })
	if status, _, _ := s.ask(t, "GET", at); status != 400 {
		t.Errorf("an address that is not registered: %d", status)
	}
}

func TestTwoTabsSignInAtOnce(t *testing.T) {
	s := newSite(t)
	_, _, first := s.ask(t, "GET", s.url+"/api/auth/sign-in?to=/one")
	_, _, second := s.ask(t, "GET", s.url+"/api/auth/sign-in?to=/two")
	for want, at := range map[string]string{"page /one": first.String(), "page /two": second.String()} {
		if _, text, _ := s.ask(t, "GET", at+"&person=ada"); text != want {
			t.Errorf("%s; want %s", text, want)
		}
	}
}

func TestSigningInLeadsOnlyToTheConsole(t *testing.T) {
	s := newSite(t)
	for _, to := range []string{"https://evil.example.com/", "//evil.example.com", `/\evil.example.com`, "/api/v1/me", "/signed-out", "projects", "/a\tb"} {
		if at := s.signIn(t, to); at != "page /" {
			t.Errorf("%q leads to %s", to, at)
		}
	}
}

func TestTheCookieOfASecureSite(t *testing.T) {
	c := catalysttest.New(t)
	client := c.Client(t)
	service, err := signin.New("https://isotope.example.com", client, identity.NewAuthenticator(client, nil), nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	service.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/api/auth/sign-in", nil))
	cookie := w.Header().Get("Set-Cookie")
	for _, part := range []string{"__Host-isotope-sign-in-", "Path=/;", "HttpOnly", "Secure", "SameSite=Lax"} {
		if !strings.Contains(cookie, part) {
			t.Errorf("%s has no %s", cookie, part)
		}
	}
}
