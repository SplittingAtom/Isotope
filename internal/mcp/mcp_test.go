package mcp_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/splittingatom/isotope/internal/mcp"
)

type bearer struct{ header, value string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(b.header, b.value)
	return http.DefaultTransport.RoundTrip(r)
}

func serve(t *testing.T, api http.HandlerFunc, readOnly bool) string {
	t.Helper()
	behind := httptest.NewServer(api)
	t.Cleanup(behind.Close)
	handler, err := mcp.New(mcp.Options{API: behind.URL, ReadOnly: readOnly, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

func connect(t *testing.T, at string, with bearer) *sdk.ClientSession {
	t.Helper()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: at, HTTPClient: &http.Client{Transport: with}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func said(r *sdk.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if text, ok := c.(*sdk.TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

func TestTheCredentialIsPassedOnAndNothingElse(t *testing.T) {
	at := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "key" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("the API got %v", r.Header)
		}
		switch r.URL.EscapedPath() {
		case "/api/v1/me":
			_, _ = io.WriteString(w, `{"readOnly":false}`)
		// A name cannot reach another path.
		case "/api/v1/projects/..%2Fme/databases/a%2Fb":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"error":{"code":"invalid","message":"that is no name","fields":[{"field":"project","message":"use lowercase letters"}]}}`)
		case "/api/v1/namespaces":
			http.Redirect(w, r, "/api/v1/elsewhere", http.StatusFound)
		default:
			t.Errorf("the API was asked for %s", r.URL.EscapedPath())
		}
	}, false)
	session := connect(t, at, bearer{"X-API-Key", "key"})
	r, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "describe_database", Arguments: map[string]any{"project": "../me", "database": "a/b"}})
	if err != nil || !r.IsError || said(r) != "that is no name\nproject: use lowercase letters" {
		t.Errorf("got %v, %v", r, err)
	}
	if r, err = session.CallTool(t.Context(), &sdk.CallToolParams{Name: "list_namespaces"}); err != nil || !r.IsError || strings.Contains(said(r), "elsewhere") {
		t.Errorf("got %v, %v", r, err)
	}
}

func TestReadingOnly(t *testing.T) {
	for name, whole := range map[string]bool{"the installation": true, "the token": false} {
		t.Run(name, func(t *testing.T) {
			at := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("the API got a %s for %s", r.Method, r.URL)
				}
				if whole {
					_, _ = io.WriteString(w, `{"readOnly":false}`)
				} else {
					_, _ = io.WriteString(w, `{"readOnly":true}`)
				}
			}, whole)
			session := connect(t, at, bearer{"Authorization", "Bearer x"})
			list, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			refused := 0
			for _, tool := range list.Tools {
				if tool.Annotations.ReadOnlyHint {
					continue
				}
				arguments := map[string]any{}
				for _, name := range required(tool) {
					arguments[name] = "x"
				}
				if tool.Name == "set_extensions" {
					arguments["extensions"] = []string{}
				}
				if tool.Name == "set_parameters" {
					arguments["parameters"] = map[string]string{}
				}
				r, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: tool.Name, Arguments: arguments})
				if err != nil || !r.IsError || !strings.Contains(said(r), "changes something") {
					t.Errorf("%s: got %v, %v", tool.Name, r, err)
				}
				refused++
			}
			if refused != 22 {
				t.Errorf("%d changing tools", refused)
			}
		})
	}
}

func required(t *sdk.Tool) (names []string) {
	schema, _ := t.InputSchema.(map[string]any)
	list, _ := schema["required"].([]any)
	for _, name := range list {
		names = append(names, name.(string))
	}
	return names
}

func TestWhoMayNotEnter(t *testing.T) {
	at := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"unauthenticated","message":"the token is not valid"}}`)
	}, false)
	for header, want := range map[string]string{"": "the Isotope console makes one", "Bearer wr0ng": "the token is not valid"} {
		request, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, at, strings.NewReader(`{}`))
		if header != "" {
			request.Header.Set("Authorization", header)
		}
		answer, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(answer.Body)
		_ = answer.Body.Close()
		if answer.StatusCode != http.StatusUnauthorized || answer.Header.Get("WWW-Authenticate") == "" || !strings.Contains(string(text), want) || strings.Contains(string(text), "wr0ng") {
			t.Errorf("%q: got %d %s", header, answer.StatusCode, text)
		}
	}
	if _, err := mcp.New(mcp.Options{API: "isotope-api"}); err == nil {
		t.Error("an address without a scheme was accepted")
	}
}

func TestACopyAnswersWithTheOperationOfTheNewDatabase(t *testing.T) {
	asked := 0
	at := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/me":
			_, _ = io.WriteString(w, `{}`)
		case "POST /api/v1/projects/shop/restores":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"database":"notes","name":"copy","pointInTime":"2027-01-31T09:30:00Z"}` {
				t.Errorf("got %s", body)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"copy-1","name":"copy"}`)
		case "GET /api/v1/projects/shop/restores/copy-1":
			_, _ = io.WriteString(w, `{"id":"copy-1","status":{"phase":"Creating"}}`)
		case "GET /api/v1/projects/shop/databases/copy":
			if asked++; asked < 3 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"message":"there is none"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"name":"copy","operation":{"name":"copy-9-1"}}`)
		default:
			t.Errorf("got %s %s", r.Method, r.URL)
		}
	}, false)
	r, err := connect(t, at, bearer{"Authorization", "Bearer x"}).CallTool(t.Context(), &sdk.CallToolParams{Name: "restore_database",
		Arguments: map[string]any{"project": "shop", "database": "notes", "name": "copy", "pointInTime": "2027-01-31T09:30:00Z"}})
	if err != nil || r.IsError || !strings.Contains(said(r), `"operation":{"name":"copy-9-1"}`) {
		t.Errorf("got %v, %v", r, err)
	}
}

func TestTheLimitsOfSQLAreToldAsTheyAre(t *testing.T) {
	settings := `{"inForce":{"sqlMaxRows":250,"sqlTimeoutSeconds":12}}`
	at := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me":
			_, _ = io.WriteString(w, `{}`)
		case "/api/v1/settings":
			if settings == "" {
				w.WriteHeader(http.StatusInternalServerError)
			}
			_, _ = io.WriteString(w, settings)
		default:
			t.Errorf("the API was asked for %s", r.URL)
		}
	}, false)
	for _, want := range []string{"At most 250 rows and 4 MiB are returned, and a statement is stopped after 12 seconds.", "At most 5 rows", "Rows, time and size are limited."} {
		// Every connection asks anew.
		list, err := connect(t, at, bearer{"Authorization", "Bearer x"}).ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		told := 0
		for _, tool := range list.Tools {
			if strings.Contains(tool.Description, want) {
				told++
			}
		}
		if told != 2 {
			t.Errorf("%d tools say %q", told, want)
		}
		if settings = `{"inForce":{"sqlMaxRows":5,"sqlTimeoutSeconds":12}}`; strings.Contains(want, "At most 5 ") {
			settings = ""
		}
	}
}
