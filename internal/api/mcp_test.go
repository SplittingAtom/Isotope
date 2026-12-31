package api_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/internal/mcp"
)

// agent is an MCP client with somebody's credential.
type agent struct {
	*sdk.ClientSession
	said *strings.Builder
	used map[string]bool
}

type withCredential string

func (c withCredential) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(c))
	return http.DefaultTransport.RoundTrip(r)
}

func (a agent) try(t *testing.T, tool string, in map[string]any) (map[string]any, string) {
	t.Helper()
	r, err := a.CallTool(t.Context(), &sdk.CallToolParams{Name: tool, Arguments: in})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	a.used[tool] = true
	text, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	a.said.Write(text)
	if r.IsError {
		return nil, r.Content[0].(*sdk.TextContent).Text
	}
	out, _ := r.StructuredContent.(map[string]any)
	return out, ""
}

func (a agent) do(t *testing.T, tool string, in map[string]any) map[string]any {
	t.Helper()
	out, refused := a.try(t, tool, in)
	if refused != "" {
		t.Fatalf("%s was refused: %s", tool, refused)
	}
	return out
}

// follow waits for the operation that a tool answered with.
func (a agent) follow(t *testing.T, out map[string]any) {
	t.Helper()
	started, _ := out["operation"].(map[string]any)
	name, _ := started["name"].(string)
	if name == "" {
		t.Fatalf("there is no operation in %v", out)
	}
	eventually(t, "the operation "+name, func() string {
		now, refused := a.try(t, "get_operation", map[string]any{"project": "shop", "operation": name})
		if phase := now["phase"]; phase == "Failed" {
			t.Fatal(now)
		} else if phase != "Succeeded" {
			return refused + ": " + text(now)
		}
		return ""
	})
}

func text(v any) string { b, _ := json.Marshal(v); return string(b) }

// TestAgent does what an agent would, with every tool there is.
func TestAgent(t *testing.T) {
	w := newWorld(t)
	w.operate(t)
	handler, err := mcp.New(mcp.Options{API: w.url, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	var said strings.Builder
	used := map[string]bool{}
	connect := func(credential string) agent {
		session, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(t.Context(),
			&sdk.StreamableClientTransport{Endpoint: server.URL, HTTPClient: &http.Client{Transport: withCredential(credential)}, DisableStandaloneSSE: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return agent{session, &said, used}
	}

	w.must(t, "key-admin", "POST", "/object-stores", goodStore, 201)
	eventually(t, "the store", func() string {
		if a := w.must(t, "key-admin", "GET", "/object-stores", "", 200); !strings.Contains(a.text, `"phase":"Ready"`) {
			return a.text
		}
		return ""
	})
	for name, groups := range map[string]string{"shop": `{"owners":["Shop Leads"],"members":["Shop"],"viewers":["Support"]}`, "finance": `{"owners":["Finance"]}`} {
		w.must(t, "key-admin", "POST", "/projects", `{"name":"`+name+`","objectStore":"main","groups":`+groups+`}`, 201)
		eventually(t, "the project "+name, func() string {
			if a := w.must(t, "key-admin", "GET", "/projects/"+name, "", 200); a.at("status.phase") != "Ready" {
				return a.text
			}
			return ""
		})
	}
	for _, o := range []client.Object{&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "web"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-shop", Name: "notes-ca"}, Data: map[string][]byte{"ca.crt": []byte("the authority")}}} {
		if err := w.kube.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	w.must(t, "key-admin", "PUT", "/namespaces/web", "", 200)
	token := func(key, limits string) string {
		secret, _ := w.must(t, key, "POST", "/tokens", `{"name":"coding agent","limits":`+limits+`,"expiresInDays":1}`, 201).at("secret").(string)
		return secret
	}
	member := connect(token("key-member", `{"project":"shop"}`))
	on := func(more map[string]any) map[string]any {
		out := map[string]any{"project": "shop", "database": "notes"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	inShop := map[string]any{"project": "shop"}

	// ac-1: a database, and access to it for an application.
	if got := text(member.do(t, "list_projects", nil)); !strings.Contains(got, `"shop"`) || strings.Contains(got, "finance") {
		t.Error(got)
	}
	if got := text(member.do(t, "list_catalog", nil)); !strings.Contains(got, `"small"`) || !strings.Contains(got, `"statement_timeout"`) || !strings.Contains(got, `"release":"18.`) || strings.Contains(got, "sha256") {
		t.Error(got)
	}
	member.follow(t, member.do(t, "create_database", map[string]any{"project": "shop", "name": "notes", "version": "18", "preset": "small", "storage": "1Gi", "extensions": []string{"pg_trgm"}}))
	if got := text(member.do(t, "list_namespaces", nil)); !strings.Contains(got, `"web"`) {
		t.Error(got)
	}
	issued := member.do(t, "issue_credential", on(map[string]any{"name": "app", "access": "read-write", "namespace": "web"}))
	if at := text(issued["application"]); at != `{"namespace":"web","secretName":"app"}` {
		t.Errorf("the credential is at %s", at)
	}
	passwords := map[string]bool{}
	password := func() {
		t.Helper()
		eventually(t, "a password that is new", func() string {
			var s corev1.Secret
			if err := w.kube.Get(t.Context(), client.ObjectKey{Namespace: "web", Name: "app"}, &s); err != nil {
				return err.Error()
			}
			if p := string(s.Data["password"]); p != "" && !passwords[p] {
				passwords[p] = true
				return ""
			}
			return "it is not"
		})
		eventually(t, "the credential", func() string {
			if got := text(member.do(t, "list_credentials", on(nil))); !strings.Contains(got, `"phase":"Ready"`) {
				return got
			}
			return ""
		})
	}
	password()
	member.do(t, "rotate_credential", on(map[string]any{"credential": "app"}))
	password()

	// Changes, each as an operation.
	for _, change := range []struct {
		tool string
		in   map[string]any
		want string
	}{
		{"set_extensions", map[string]any{"extensions": []string{"hstore"}}, `"extensions":["hstore"]`},
		{"set_parameters", map[string]any{"parameters": map[string]string{"statement_timeout": "30s"}}, `"parameters":{"statement_timeout":"30s"}`},
		{"resize_database", map[string]any{"preset": "medium"}, `"preset":"medium"`},
		{"update_database", map[string]any{"shape": "highly-available", "storage": "2Gi", "storageGrowthLimit": "4Gi", "retentionDays": 9, "maintenanceWindow": map[string]any{"day": "sunday", "startUTC": "03:00"}, "deletionProtection": false}, `"shape":"highly-available"`},
		{"update_database", map[string]any{"storageGrowthLimit": ""}, `"storage":"2Gi"`},
		{"stop_database", nil, `"state":"stopped"`},
		{"start_database", nil, `"state":"running"`},
	} {
		member.follow(t, member.do(t, change.tool, on(change.in)))
		if got := text(member.do(t, "describe_database", on(nil))); !strings.Contains(got, change.want) {
			t.Errorf("after %s: %s", change.tool, got)
		}
	}
	if got := text(member.do(t, "describe_database", on(nil))); strings.Contains(got, "storageGrowthLimit") || !strings.Contains(got, `"retentionDays":9`) || !strings.Contains(got, `"startUTC":"03:00"`) {
		t.Error(got)
	}

	if got := text(member.do(t, "preview_change", on(map[string]any{"preset": "small", "storage": "3Gi", "extensions": []string{"hstore"}, "parameters": map[string]string{"statement_timeout": "30s"}}))); !strings.Contains(got, `"restarts":true`) || !strings.Contains(got, "3Gi") {
		t.Error(got)
	}
	owner := connect("key-owner")
	owner.do(t, "set_project_window", map[string]any{"project": "shop", "day": "monday", "startUTC": "04:00"})
	if got := text(owner.do(t, "list_projects", nil)); !strings.Contains(got, `"day":"monday"`) {
		t.Error(got)
	}
	if got := text(owner.do(t, "list_audit", map[string]any{"project": "shop", "database": "notes"})); !strings.Contains(got, "small → medium") || !strings.Contains(got, `"agent":"coding agent"`) {
		t.Error(got)
	}
	if _, refused := member.try(t, "set_project_window", map[string]any{"project": "shop", "day": "monday", "startUTC": "04:00"}); refused == "" {
		t.Error("a member set the window of the project")
	}

	// What it does and says, in short.
	if got := text(member.do(t, "get_metrics", on(map[string]any{"range": "24h"}))); !strings.Contains(got, `"recoverable-window"`) || !strings.Contains(got, `"stepSeconds":4547`) {
		t.Error(got)
	}
	member.do(t, "get_top_queries", on(map[string]any{"order": "calls", "limit": 5}))
	if got := text(member.do(t, "get_logs", on(map[string]any{"severity": "error"}))); !strings.Contains(got, "42P01") || strings.Contains(got, "checkpoint") || strings.Contains(got, "Hunter2") {
		t.Error(got)
	}

	// Its data, as far as the person may.
	member.do(t, "run_sql_write", on(map[string]any{"statement": "create table notes (id int primary key, body text)"}))
	member.do(t, "run_sql_write", on(map[string]any{"statement": "create index by_body on notes (body)"}))
	member.do(t, "run_sql_write", on(map[string]any{"statement": "insert into notes values (1, 'one'), (2, 'two')"}))
	if got := text(member.do(t, "run_sql", on(map[string]any{"statement": "select id from notes order by id", "maxRows": 1}))); !strings.Contains(got, `"rows":[["1"]]`) || !strings.Contains(got, `"truncated":true`) || !strings.Contains(got, "cut short after 1 row") {
		t.Error(got)
	}
	if got := text(member.do(t, "describe_schema", on(map[string]any{"table": "notes"}))); !strings.Contains(got, `"name":"body"`) || !strings.Contains(got, `"primaryKey":["id"]`) || !strings.Contains(got, "CREATE INDEX by_body") {
		t.Error(got)
	}
	if got := text(member.do(t, "list_statements", on(nil))); !strings.Contains(got, `"agent":"coding agent"`) || !strings.Contains(got, `insert into notes`) {
		t.Error(got)
	}

	// The API's refusals reach the agent in its words.
	for _, bad := range []struct {
		tool string
		in   map[string]any
		want string
	}{
		{"create_database", map[string]any{"project": "shop", "name": "huge", "version": "18", "preset": "large", "storage": "500Gi"}, "500Gi requested"},
		{"update_database", on(nil), "nothing to change was given"},
		{"update_database", on(map[string]any{"storage": "1Gi"}), "2Gi"},
		{"set_parameters", on(map[string]any{"parameters": map[string]string{"fsync": "off"}}), "fsync"},
		{"restore_database", on(map[string]any{"name": "copy"}), "either pointInTime or backup"},
		{"apply_upgrade", on(nil), "upgrade"},
		{"run_sql", on(map[string]any{"statement": "delete from notes"}), "It ran read-only"},
		{"upgrade_database", on(map[string]any{"version": "18"}), "runs Postgres 18 already"},
		{"check_upgrade", on(map[string]any{"version": "next"}), "a major version, such as 19"},
		{"defer_upgrade", on(map[string]any{"until": "2020-01-01T00:00:00Z"}), "upgrade"},
	} {
		if _, refused := member.try(t, bad.tool, bad.in); !strings.Contains(refused, bad.want) {
			t.Errorf("%s: got %q", bad.tool, refused)
		}
	}
	if got := text(member.do(t, "list_pending_upgrades", nil)); got != `{"items":[]}` {
		t.Error(got)
	}

	// ac-4: a tool can do what the person may, less what the token leaves out.
	outside := map[string]any{"project": "finance", "name": "mine", "version": "18", "preset": "small", "storage": "1Gi"}
	for _, who := range []agent{member, connect("key-member")} {
		if _, refused := who.try(t, "create_database", outside); !strings.Contains(refused, "finance") {
			t.Errorf("in another project: got %q", refused)
		}
	}
	outside["project"] = "shop"
	for name, who := range map[string]agent{"a viewer": connect("key-viewer"), "a token for one database": connect(token("key-owner", `{"project":"shop","database":"notes"}`)), "a token to read": connect(token("key-owner", `{"project":"shop","readOnly":true}`))} {
		if _, refused := who.try(t, "create_database", outside); refused == "" {
			t.Errorf("%s created a database", name)
		}
	}
	other := connect("key-member2")
	if _, refused := other.try(t, "delete_database", on(nil)); refused == "" {
		t.Error("a member deleted the database of another")
	}
	if _, refused := other.try(t, "run_sql", on(map[string]any{"statement": "delete from notes"})); !strings.Contains(refused, "you may only read") {
		t.Error(refused)
	}
	if _, refused := other.try(t, "run_sql_write", on(map[string]any{"statement": "delete from notes"})); !strings.Contains(refused, "you may only read") || !strings.Contains(refused, "whoever manages it can let you change data") {
		t.Error(refused)
	}
	if got := text(member.do(t, "list_operations", map[string]any{"project": "shop", "limit": 200})); strings.Contains(got, "Person member2") || !strings.Contains(got, `"agent":"coding agent"`) {
		t.Error(got)
	}

	// Backups, and the end.
	member.do(t, "create_backup", on(map[string]any{"name": "before"}))
	if got := text(member.do(t, "list_backups", on(nil))); !strings.Contains(got, `"before"`) {
		t.Error(got)
	}
	// There is no backup in the store here, so neither gets far.
	member.try(t, "clone_database", on(map[string]any{"name": "copy"}))
	member.try(t, "delete_backup", map[string]any{"project": "shop", "backup": "before"})
	if got := text(member.do(t, "check_upgrade", on(map[string]any{"version": "19"}))); !strings.Contains(got, `"blockers":[]`) || !strings.Contains(got, `"phase":"Ready"`) {
		t.Error(got)
	}
	if got := text(member.do(t, "rehearse_upgrade", on(map[string]any{"version": "19"}))); !strings.Contains(got, `"type":"upgrade-rehearsal"`) {
		t.Error(got)
	}
	if got := text(member.do(t, "upgrade_database", on(map[string]any{"version": "19"}))); !strings.Contains(got, `"type":"major-upgrade"`) {
		t.Error(got)
	}
	if got := text(member.do(t, "list_upgrade_checks", on(nil))); !strings.Contains(got, `"rehearse":true`) {
		t.Error(got)
	}
	member.do(t, "list_restores", inShop)
	member.do(t, "revoke_credential", on(map[string]any{"credential": "app"}))
	if out := member.do(t, "delete_database", on(nil)); out["operation"].(map[string]any)["name"] == nil {
		t.Error(out)
	}
	member.do(t, "list_databases", nil)
	member.do(t, "list_databases", inShop)
	member.do(t, "list_deleted_databases", inShop)

	// ac-2: every tool was used, and no answer has a password.
	list, err := member.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if !used[tool.Name] {
			t.Errorf("%s was not used", tool.Name)
		}
	}
	if len(passwords) != 2 {
		t.Errorf("there were %d passwords", len(passwords))
	}
	for p := range passwords {
		if strings.Contains(said.String(), p) {
			t.Error("a password is in the answer of a tool")
		}
	}
	if strings.Contains(said.String(), "postgresql://") {
		t.Error("a connection string is in the answer of a tool")
	}
}
