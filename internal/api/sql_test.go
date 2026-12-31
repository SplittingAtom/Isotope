package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSQL(t *testing.T) {
	w := newWorld(t)
	w.operate(t)
	w.must(t, "key-admin", "POST", "/object-stores", goodStore, 201)
	eventually(t, "the store", func() string {
		if a := w.must(t, "key-admin", "GET", "/object-stores", "", 200); !strings.Contains(a.text, `"phase":"Ready"`) {
			return a.text
		}
		return ""
	})
	w.must(t, "key-admin", "POST", "/projects", `{"name":"shop","objectStore":"main","groups":{"owners":["Shop Leads"],"members":["Shop"],"viewers":["Support"]}}`, 201)
	eventually(t, "the project", func() string {
		if a := w.must(t, "key-admin", "GET", "/projects/shop", "", 200); a.at("status.phase") != "Ready" {
			return a.text
		}
		return ""
	})
	w.must(t, "key-member", "POST", "/projects/shop/databases", `{"name":"mine","preset":"small","storage":"1Gi","postgres":{"version":"18"}}`, 201)
	const mine = "/projects/shop/databases/mine"
	w.finish(t)
	run := func(t *testing.T, key, statement, more string, want int) answer {
		t.Helper()
		return w.must(t, key, "POST", mine+"/sql", fmt.Sprintf(`{"statement":%q%s}`, statement, more), want)
	}
	const changing = `,"allowChanges":true`
	// The first has to wait for the server that stands in for the database.
	eventually(t, "a server", func() string {
		if a := w.call(t, "key-member", "POST", mine+"/sql", `{"statement":"create table sales (id int primary key, who text)","allowChanges":true}`); a.status != 200 {
			return a.text
		}
		return ""
	})
	if a := run(t, "key-member", "insert into sales select n, 'secret customer ' || n from generate_series(1, 5) n", changing, 200); a.at("command") != "INSERT 0 5" || a.at("rowCount") != 5.0 || a.at("access") != "owner" {
		t.Error(a.text)
	}

	t.Run("rows", func(t *testing.T) {
		a := run(t, "key-member2", "select id, who, null as nothing from sales order by id", `,"maxRows":2`, 200)
		if !strings.Contains(a.text, `"rows":[["1","secret customer 1",null],["2","secret customer 2",null]]`) || a.at("truncated") != true || !strings.Contains(a.text, "cut short after 2 rows") || a.at("limits.maxRows") != 2.0 || a.at("limits.timeoutSeconds") != 30.0 {
			t.Error(a.text)
		}
		if a := run(t, "key-member", "select * from sales", "", 200); a.at("truncated") != false || a.at("access") != "read-only" || a.at("message") != nil {
			t.Error(a.text)
		}
		if a := run(t, "key-member", "select * from sale", "", 422); !strings.Contains(a.text, `relation \"sale\" does not exist`) || a.at("error.position") != 15.0 || a.fields() != "statement" {
			t.Error(a.text)
		}
		run(t, "key-member", "select 1; select 2", "", 422)
		run(t, "key-member", " ", "", 422)
		if a := run(t, "key-member", "select 1", `,"maxRows":1001`, 422); !strings.Contains(a.text, "at most 1000 rows") || a.fields() != "maxRows" {
			t.Error(a.text)
		}
	})

	t.Run("who may do what", func(t *testing.T) {
		for _, key := range []string{"key-viewer", "key-viewer"} {
			if a := run(t, key, "select 1", "", 403); !strings.Contains(a.text, "needs the role member") {
				t.Error(a.text)
			}
		}
		w.must(t, "key-viewer", "GET", mine+"/schema", "", 403)
		run(t, "key-outsider", "select 1", "", 404)
		w.must(t, "key-outsider", "GET", mine+"/schema", "", 404)
		access := func(key, want string) {
			t.Helper()
			if a := w.must(t, key, "GET", mine, "", 200); a.at("sqlAccess") != want {
				t.Errorf("%s has %v, want %s", key, a.at("sqlAccess"), want)
			}
		}
		access("key-viewer", "none")
		access("key-member", "owner")
		access("key-owner", "owner")
		access("key-member2", "read-only")

		// A write is refused, whether it was meant as one or not, and says who can help.
		for _, more := range []string{"", changing} {
			if a := run(t, "key-member2", "delete from sales", more, 403); !strings.Contains(a.text, "whoever manages it can let you change data") {
				t.Error(a.text)
			}
		}
		if a := run(t, "key-member", "delete from sales", "", 403); !strings.Contains(a.text, "run it again with changes allowed") {
			t.Error(a.text)
		}
		if a := run(t, "key-member2", "select count(*) from sales", "", 200); !strings.Contains(a.text, `[["5"]]`) {
			t.Error(a.text)
		}
		w.must(t, "key-member2", "PATCH", mine, `{"sqlWriters":["member2@example.com"]}`, 403)
		if a := w.must(t, "key-member", "PATCH", mine, `{"sqlWriters":["no address"]}`, 422); !strings.Contains(a.text, "is not an email address") || a.fields() != "sqlWriters" {
			t.Error(a.text)
		}
		w.must(t, "key-member", "PATCH", mine, `{"sqlWriters":[" Member2@Example.com ","member2@example.com","viewer@example.com"]}`, 200)
		if a := w.must(t, "key-member", "GET", mine, "", 200); !strings.Contains(a.text, `"sqlWriters":["member2@example.com","viewer@example.com"]`) {
			t.Error(a.text)
		}
		w.finish(t)
		access("key-member2", "read-write")
		access("key-viewer", "none") // It adds nothing to who may run SQL at all.
		run(t, "key-viewer", "select 1", changing, 403)
		run(t, "key-member2", "update sales set who = 'somebody' where id = 5", changing, 200)
		run(t, "key-member2", "delete from sales where id = 5", "", 403)
		if a := run(t, "key-member2", "drop table sales", changing, 403); !strings.Contains(a.text, "and not its tables") {
			t.Error(a.text)
		}
		if a := w.must(t, "key-owner", "GET", "/projects/shop/audit", "", 200); !strings.Contains(a.text, "sqlWriters: none → member2@example.com, viewer@example.com") || strings.Contains(a.text, "run-sql") {
			t.Error(a.text)
		}

		// A token that only reads does so for whoever may do more.
		a := w.must(t, "key-member", "POST", "/tokens", `{"name":"reader","limits":{"project":"shop","database":"mine","readOnly":true},"expiresInDays":1}`, 201)
		token, _ := a.at("secret").(string)
		run(t, token, "select 1", "", 200)
		if a := run(t, token, "delete from sales", changing, 403); !strings.Contains(a.text, "can only read") {
			t.Error(a.text)
		}
		run(t, token, "delete from sales", "", 403)
		access(token, "read-only")
	})

	t.Run("limits of the installation", func(t *testing.T) {
		w.must(t, "key-admin", "PUT", "/settings", `{"sqlMaxRows":3,"sqlTimeoutSeconds":1}`, 200)
		eventually(t, "the limits", func() string {
			if a := w.must(t, "key-member", "GET", "/settings", "", 200); a.at("inForce.sqlMaxRows") != 3.0 {
				return a.text
			}
			return ""
		})
		if a := run(t, "key-member", "select * from sales", "", 200); a.at("truncated") != true || a.at("rowCount") != 3.0 {
			t.Error(a.text)
		}
		if a := run(t, "key-member", "select pg_sleep(30)", "", 422); !strings.Contains(a.text, "time limit of 1s") {
			t.Error(a.text)
		}
		w.must(t, "key-admin", "PUT", "/settings", `{"sqlTimeoutSeconds":301}`, 422)
		w.must(t, "key-admin", "PUT", "/settings", `{}`, 200)
		eventually(t, "the limits as installed", func() string {
			if a := w.must(t, "key-member", "GET", "/settings", "", 200); a.at("inForce.sqlMaxRows") != 1000.0 || a.at("inForce.keepStatementsDays") != 90.0 {
				return a.text
			}
			return ""
		})
	})

	t.Run("few at once", func(t *testing.T) {
		// They try until they are in, as the question below may take the place of one.
		var all sync.WaitGroup
		full := make(chan struct{})
		for range 4 {
			all.Go(func() {
				for {
					w.call(t, "key-member", "POST", mine+"/sql", `{"statement":"select pg_sleep(1)"}`)
					select {
					case <-full:
						return
					case <-time.After(20 * time.Millisecond):
					}
				}
			})
		}
		busy := func() string {
			a := w.call(t, "key-member2", "POST", mine+"/sql", `{"statement":"select 1"}`)
			if a.status != http.StatusConflict || a.at("error.code") != "busy" {
				time.Sleep(100 * time.Millisecond)
				return a.text
			}
			return ""
		}
		func() {
			defer all.Wait()
			defer close(full)
			eventually(t, "a refusal", busy)
		}()
		run(t, "key-member2", "select 1", "", 200)
	})

	t.Run("schema", func(t *testing.T) {
		if a := w.must(t, "key-member2", "GET", mine+"/schema?table=sales", "", 200); !strings.Contains(a.text, `"primaryKey":["id"]`) || !strings.Contains(a.text, `{"name":"who","type":"text","nullable":true}`) || a.at("truncated") != false {
			t.Error(a.text)
		}
	})

	t.Run("the record", func(t *testing.T) {
		run(t, "key-member", "create role x password 'Hunter2'", changing, 403)
		run(t, "key-member", "insert into sales values (1, 'secret duplicate')", changing, 422)
		a := w.must(t, "key-owner", "GET", "/projects/shop/statements?database=mine&limit=200", "", 200)
		for _, want := range []string{`"statement":"insert into sales select n, 'secret customer ' || n from generate_series(1, 5) n","access":"owner","outcome":"done","rowCount":5`, `"id":"member2"`, `"agent":"reader"`, `password '***'`,
			`"statement":"select 1","outcome":"refused","message":"running SQL needs the role member`, "stopped at the time limit", `"message":"Postgres refused it with error 23505."`, `"truncated":true`} {
			if !strings.Contains(a.text, want) {
				t.Errorf("no %s in %s", want, a.text)
			}
		}
		// Nothing that a database answered is kept, nor in the log, whatever Postgres quotes.
		run(t, "key-member", "select who as leaked from sales where id = 1", "", 200)
		for name, text := range map[string]string{"records": w.must(t, "key-owner", "GET", "/projects/shop/statements?limit=200", "", 200).text, "log": w.log.String()} {
			for _, never := range []string{"secret customer 1", "(id)=(1)", "Hunter2"} {
				if strings.Contains(text, never) {
					t.Errorf("the %s have %q", name, never)
				}
			}
		}
		if !strings.Contains(w.log.String(), "record=statement") {
			t.Error("the log has no statements")
		}
		// Whoever manages the database sees all of its statements, and others their own.
		if a := w.must(t, "key-member", "GET", "/projects/shop/statements?database=mine&limit=200", "", 200); !strings.Contains(a.text, `"id":"member2"`) {
			t.Error(a.text)
		}
		if a := w.must(t, "key-member2", "GET", "/projects/shop/statements?database=mine&limit=200", "", 200); strings.Contains(a.text, `"id":"member"`) || !strings.Contains(a.text, `"id":"member2"`) {
			t.Error(a.text)
		}
		if a := w.must(t, "key-member", "GET", "/projects/shop/statements?limit=200", "", 200); strings.Contains(a.text, `"id":"member2"`) {
			t.Error(a.text)
		}
		w.must(t, "key-outsider", "GET", "/projects/shop/statements", "", 404)
	})

	t.Run("a stopped database", func(t *testing.T) {
		w.must(t, "key-member", "PATCH", mine, `{"state":"stopped"}`, 200)
		w.finish(t)
		if a := run(t, "key-member", "select 1", "", 409); !strings.Contains(a.text, "does not run now") {
			t.Error(a.text)
		}
	})

	t.Run("without a record nothing runs", func(t *testing.T) {
		w.records.Close()
		if a := w.call(t, "key-member", "POST", mine+"/sql", `{"statement":"select 1"}`); a.status != 503 || !strings.Contains(a.text, "every statement is recorded") {
			t.Error(a.text)
		}
	})
}
