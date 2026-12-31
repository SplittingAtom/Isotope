package api_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"sigs.k8s.io/yaml"

	"github.com/splittingatom/isotope/internal/mcp"
)

// people are the operations of the API, or a field or query of one after a space, that have no
// tool for agents, and why. Everything else needs one: whatever somebody can do in the console, an
// agent can do for them. Add to this only what the spec leaves to people (R-MCP-6).
//
//nolint:gochecknoglobals // It is a table.
var people = map[string]string{
	"update-project groups":      "the groups of a project",
	"list-audit":                 administrators,
	"get-usage":                  administrators,
	"put-catalog":                administrators,
	"put-parameters":             administrators,
	"put-preset":                 administrators,
	"delete-preset":              administrators,
	"put-settings":               administrators,
	"list-object-stores":         administrators,
	"create-object-store":        administrators,
	"delete-object-store":        administrators,
	"replace-object-store-keys":  administrators,
	"create-project":             administrators,
	"delete-project":             administrators,
	"update-project quota":       administrators,
	"update-project objectStore": administrators,
	"admit-namespace":            administrators,
	"issue-superuser-credential": administrators,
	"dismiss-namespace":          administrators,
	"list-namespaces ?all":       administrators,

	// An agent never gets a password or a token, and the API lets no token manage tokens.
	"issue-personal-credential": secrets,
	"list-tokens":               secrets,
	"create-token":              secrets,
	"revoke-token":              secrets,
}

const (
	administrators = "for platform administrators"
	secrets        = "the password or tokens of a person"
)

type bodyShape struct {
	Ref        string               `json:"$ref"`
	Properties map[string]bodyShape `json:"properties"`
	Items      *bodyShape           `json:"items"`
}

type described struct {
	Paths map[string]map[string]struct {
		OperationID string `json:"operationId"`
		Parameters  []struct{ Name, In string }
		RequestBody struct {
			Content map[string]struct{ Schema bodyShape }
		} `json:"requestBody"`
		Responses map[string]struct {
			Content map[string]struct{ Schema bodyShape }
		}
	}
	Components struct{ Schemas map[string]bodyShape }
}

func (d *described) whole(s bodyShape) bodyShape {
	if name, ok := strings.CutPrefix(s.Ref, "#/components/schemas/"); ok {
		return d.Components.Schemas[name]
	}
	return s
}

// fields are the names of all that a body can have, as in postgres.version.
func (d *described) fields(s bodyShape, under string) (names []string) {
	properties := d.whole(s).Properties
	if len(properties) == 0 && under != "" {
		return []string{strings.TrimSuffix(under, ".")}
	}
	for name, of := range properties {
		names = append(names, d.fields(of, under+name+".")...)
	}
	return names
}

func description(t *testing.T) *described {
	t.Helper()
	text, err := os.ReadFile("../../docs/api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	d := &described{}
	if err := yaml.Unmarshal(text, d); err != nil {
		t.Fatal(err)
	}
	return d
}

// asked is what was asked of the API: operations, and "operation field" and "operation ?query".
type asked struct {
	sync.Mutex
	what map[string]bool
}

// note finds the operation of a request in the description, and what the request used of it.
func (a *asked) note(d *described, method string, at *url.URL, body []byte) {
	a.Lock()
	defer a.Unlock()
	for path, operations := range d.Paths {
		operation, ok := operations[strings.ToLower(method)]
		pattern := "^" + regexp.MustCompile(`\\\{[^/]+\\\}`).ReplaceAllString(regexp.QuoteMeta(path), "[^/]+") + "$"
		if !ok || !regexp.MustCompile(pattern).MatchString(at.EscapedPath()) {
			continue
		}
		a.what[operation.OperationID] = true
		for name := range at.Query() {
			a.what[operation.OperationID+" ?"+name] = true
		}
		var sent map[string]any
		if json.Unmarshal(body, &sent) != nil {
			continue
		}
		for _, field := range d.fields(operation.RequestBody.Content["application/json"].Schema, "") {
			if has(sent, strings.Split(field, ".")) {
				a.what[operation.OperationID+" "+field] = true
			}
		}
	}
}

func has(in map[string]any, path []string) bool {
	v, ok := in[path[0]]
	if !ok || len(path) == 1 {
		return ok
	}
	inner, _ := v.(map[string]any)
	return has(inner, path[1:])
}

// gaps are what the API can do and the tools did not, less what is for people. An exception that is
// none is a gap in the list.
func gaps(d *described, done map[string]bool, except map[string]string) (missing []string) {
	all := map[string]bool{}
	answer := func(path string) (one, item string) {
		s := d.Paths[path]["get"].Responses["200"].Content["application/json"].Schema
		if items := d.whole(s).Properties["items"].Items; items != nil {
			item = items.Ref
		}
		return s.Ref, item
	}
	for path, operations := range d.Paths {
		for method, operation := range operations {
			id := operation.OperationID
			all[id] = true
			// One of a list says nothing that the list does not.
			if list := path[:strings.LastIndex(path, "/")]; method == "get" && !done[id] && d.Paths[list] != nil {
				one, _ := answer(path)
				if _, item := answer(list); one != "" && one == item && done[d.Paths[list]["get"].OperationID] {
					continue
				}
			}
			var of []string
			for _, p := range operation.Parameters {
				if p.In == "query" {
					of = append(of, id+" ?"+p.Name)
				}
			}
			for _, field := range d.fields(operation.RequestBody.Content["application/json"].Schema, "") {
				// An exception can be for all that is under a name.
				if first := id + " " + strings.Split(field, ".")[0]; except[first] != "" {
					all[first] = true
					if done[id+" "+field] {
						missing = append(missing, first+" is for people, and a tool uses it")
					}
					continue
				}
				of = append(of, id+" "+field)
			}
			if except[id] == "" {
				if !done[id] {
					missing = append(missing, id)
					continue
				}
				for _, one := range of {
					all[one] = true
					if !done[one] && except[one] == "" {
						missing = append(missing, one)
					}
				}
			}
		}
	}
	for one := range except {
		if !all[one] {
			missing = append(missing, one+" is for people, and is not there")
		} else if done[one] {
			missing = append(missing, one+" is for people, and a tool uses it")
		}
	}
	slices.Sort(missing)
	return slices.Compact(missing)
}

// valueOf makes a value that an argument of a tool takes.
func valueOf(of map[string]any) any {
	kind, _ := of["type"].(string)
	if either, ok := of["type"].([]any); ok {
		for _, one := range either {
			if one != "null" {
				kind, _ = one.(string)
			}
		}
	}
	switch kind {
	case "integer":
		return 1
	case "boolean":
		return true
	case "array":
		items, _ := of["items"].(map[string]any)
		return []any{valueOf(items)}
	case "object":
		out := map[string]any{}
		properties, _ := of["properties"].(map[string]any)
		for name, inner := range properties {
			inner, _ := inner.(map[string]any)
			out[name] = valueOf(inner)
		}
		if len(properties) == 0 {
			out["x"] = "x"
		}
		return out
	}
	return "x"
}

// TestToolsCanDoWhatTheAPICan calls every tool with every argument it has, and compares what
// reaches the API with what the API takes (R-MCP-6, ac-24).
func TestToolsCanDoWhatTheAPICan(t *testing.T) {
	d, reached := description(t), asked{what: map[string]bool{}}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		reached.note(d, r.Method, r.URL, body)
		_, _ = io.WriteString(w, `{"id":"x","operation":{"name":"x"}}`)
	}))
	t.Cleanup(api.Close)
	handler, err := mcp.New(mcp.Options{API: api.URL, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(t.Context(),
		&sdk.StreamableClientTransport{Endpoint: server.URL, HTTPClient: &http.Client{Transport: withCredential("x")}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		in, _ := tool.InputSchema.(map[string]any)
		all, _ := valueOf(in).(map[string]any)
		if in["properties"] == nil {
			all = map[string]any{}
		}
		required, _ := in["required"].([]any)
		needed := map[string]any{}
		for _, name := range required {
			needed[name.(string)] = all[name.(string)]
		}
		// One optional argument at a time, as some exclude each other.
		calls := []map[string]any{needed}
		for name, v := range all {
			if _, ok := needed[name]; !ok {
				with := maps.Clone(needed)
				with[name] = v
				calls = append(calls, with)
			}
		}
		worked := 0
		for _, arguments := range calls {
			r, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: tool.Name, Arguments: arguments})
			if err != nil {
				t.Fatalf("%s with %v: %v", tool.Name, arguments, err)
			}
			if !r.IsError {
				worked++
			}
		}
		if worked == 0 {
			t.Errorf("%s never worked", tool.Name)
		}
	}
	for _, difference := range gaps(d, reached.what, people) {
		t.Errorf("the tools and the API differ: %s", difference)
	}
}

func TestAGapBetweenTheAPIAndTheToolsIsFound(t *testing.T) {
	d := &described{}
	if err := yaml.Unmarshal([]byte(`
paths:
  /api/v1/things:
    get: {operationId: list-things, parameters: [{name: all, in: query}], responses: {"200": {content: {application/json: {schema: {properties: {items: {items: {$ref: "#/components/schemas/Thing"}}}}}}}}}
    post: {operationId: make-thing, requestBody: {content: {application/json: {schema: {$ref: "#/components/schemas/Thing"}}}}}
  /api/v1/things/{thing}:
    get: {operationId: get-thing, responses: {"200": {content: {application/json: {schema: {$ref: "#/components/schemas/Thing"}}}}}}
    delete: {operationId: delete-thing}
components: {schemas: {Thing: {properties: {name: {}, size: {$ref: "#/components/schemas/Size"}}}, Size: {properties: {cpu: {}, memory: {}}}}}
`), d); err != nil {
		t.Fatal(err)
	}
	all := map[string]string{"GET /things?all=true": "", "POST /things": `{"name":"a","size":{"cpu":1,"memory":2}}`, "DELETE /things/a": ""}
	for name, c := range map[string]struct {
		without string
		instead map[string]string
		except  map[string]string
		want    []string
	}{
		"none":                       {},
		"an operation":               {without: "DELETE /things/a", want: []string{"delete-thing"}},
		"one for people":             {without: "DELETE /things/a", except: map[string]string{"delete-thing": "why"}},
		"a field":                    {without: "POST /things", instead: map[string]string{"POST /things": `{"name":"a","size":{"cpu":1}}`}, want: []string{"make-thing size.memory"}},
		"a field for people":         {without: "POST /things", instead: map[string]string{"POST /things": `{"name":"a"}`}, except: map[string]string{"make-thing size": "why"}},
		"a query":                    {without: "GET /things?all=true", instead: map[string]string{"GET /things": ""}, want: []string{"list-things ?all"}},
		"a list":                     {without: "GET /things?all=true", want: []string{"get-thing", "list-things"}},
		"an exception that is gone":  {except: map[string]string{"bend-thing": "why"}, want: []string{"bend-thing is for people, and is not there"}},
		"an exception that is not":   {except: map[string]string{"delete-thing": "why"}, want: []string{"delete-thing is for people, and a tool uses it"}},
		"a field that is not either": {except: map[string]string{"make-thing size": "why"}, want: []string{"make-thing size is for people, and a tool uses it"}},
	} {
		t.Run(name, func(t *testing.T) {
			a := asked{what: map[string]bool{}}
			requests := maps.Clone(all)
			delete(requests, c.without)
			maps.Copy(requests, c.instead)
			for request, body := range requests {
				method, at, _ := strings.Cut(request, " ")
				to, err := url.Parse("/api/v1" + at)
				if err != nil {
					t.Fatal(err)
				}
				a.note(d, method, to, []byte(body))
			}
			if got := gaps(d, a.what, c.except); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
