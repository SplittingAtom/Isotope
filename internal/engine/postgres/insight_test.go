package postgres

import (
	"strings"
	"testing"

	"github.com/splittingatom/isotope/internal/engine"
)

func TestHush(t *testing.T) {
	for said, want := range map[string]string{
		"alter role a password 'x''y' valid until 'z'":        "alter role a password '***' valid until 'z'",
		`create role a login PASSWORD E'a\'b'`:                "create role a login PASSWORD '***'",
		"alter role a password 'cut off":                      "alter role a password '***'",
		`unterminated quoted string at or near "'secret"`:     `unterminated quoted string at or near "'***'"`,
		`syntax error at or near "E'sec""ret'"`:               `syntax error at or near "E'***'"`,
		`syntax error at or near "selec"`:                     `syntax error at or near "selec"`,
		"password = 'secret'":                                 "password = '***'",
		"host=db password=secret user=a":                      "host=db password=*** user=a",
		"verifier SCRAM-SHA-256$4096:salt$key:other in a log": "verifier *** in a log",
		"dblink('postgres://a:secret@db/x')":                  "dblink('postgres://a:***@db/x')",
		"select password from people where id = $1":           "select password from people where id = $1",
		`password authentication failed for user "a"`:         `password authentication failed for user "a"`,
		"SELECT * FROM t WHERE url = 'https://example.com/a'": "SELECT * FROM t WHERE url = 'https://example.com/a'",
	} {
		if got := hush(said); got != want {
			t.Errorf("%s: got %s", said, got)
		}
	}
}

func TestParse(t *testing.T) {
	line, ok := parse(`{"level":"info","ts":"2026-12-31T06:00:00.5Z","logger":"postgres","msg":"record","record":{"error_severity":"DEBUG2","message":"m","detail":"password 'x'","query":"q"}}`)
	if !ok || line.Severity != "DEBUG" || line.Detail != "password '***'" || line.Time.Nanosecond() != 5e8 {
		t.Errorf("%+v", line)
	}
	for _, other := range []string{"", "text", `{"logger":"instance-manager","msg":"x","ts":"2026-12-31T06:00:00Z"}`, `{"logger":"postgres","msg":"no record","ts":"2026-12-31T06:00:00Z"}`} {
		if _, ok := parse(other); ok {
			t.Errorf("%q is a line of Postgres", other)
		}
	}
}

// The rights are for one database, and for no Secret but the two that a login needs.
func TestReads(t *testing.T) {
	db := database(nil)
	_, small := defaults()
	for _, rule := range New().Reads(db) {
		if strings.Contains(strings.Join(rule.Resources, ","), "secrets") && strings.Join(rule.ResourceNames, ",") != "notes-isotope,notes-ca" {
			t.Errorf("%+v", rule)
		}
	}
	for _, s := range New().Series(db, small) {
		if q := s.Query(120e9); !strings.Contains(q, "notes") || strings.Contains(q, "%!") {
			t.Errorf("%s: %s", s.Name, q)
		}
		if s.Name == engine.Connections && !strings.Contains(s.LimitQuery, "max_connections") {
			t.Error(s.LimitQuery)
		}
	}
}
