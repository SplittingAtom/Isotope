package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/pgtest"
)

// Everything here is done as the role that a database gives Isotope, against a real Postgres.
func TestAccess(t *testing.T) {
	ctx, server := t.Context(), pgtest.StartWithPasswords(t)
	as := func(t *testing.T, user, password, database string) (*pgx.Conn, error) {
		t.Helper()
		config, err := pgx.ParseConfig(server)
		if err != nil {
			t.Fatal(err)
		}
		if user != "" {
			config.User, config.Password = user, password
		}
		if user == manager {
			config.RuntimeParams["role"] = keeper
		}
		config.Database = database
		conn, err := pgx.ConnectConfig(ctx, config)
		if err == nil {
			t.Cleanup(func() { _ = conn.Close(ctx) })
		}
		return conn, err
	}
	login := func(t *testing.T, user, password string) *pgx.Conn {
		t.Helper()
		conn, err := as(t, user, password, "my-app")
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	do := func(t *testing.T, conn *pgx.Conn, statement, refusal string) {
		t.Helper()
		_, err := conn.Exec(ctx, statement)
		if refusal == "" && err != nil || refusal != "" && (err == nil || !strings.Contains(err.Error(), refusal)) {
			t.Errorf("%s: got %v, want %q", statement, err, refusal)
		}
	}
	root, err := as(t, "", "", "postgres")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range replicaSQL() {
		do(t, root, statement, "")
	}
	// What the operator looks for before it makes the role itself.
	var there bool
	if err := root.QueryRow(ctx, `select rolcanlogin and rolreplication and has_database_privilege(rolname, 'postgres', 'connect')
		and has_function_privilege(rolname, 'pg_catalog.pg_ls_dir(text, boolean, boolean)', 'execute') and has_function_privilege(rolname, 'pg_catalog.pg_stat_file(text, boolean)', 'execute')
		and has_function_privilege(rolname, 'pg_catalog.pg_read_binary_file(text)', 'execute') and has_function_privilege(rolname, 'pg_catalog.pg_read_binary_file(text, bigint, bigint, boolean)', 'execute')
		from pg_roles where rolname = 'streaming_replica'`).Scan(&there); err != nil || !there {
		t.Errorf("the role for standbys is not complete: %v", err)
	}
	do(t, root, `create role "my-app" login password 'owner'`, "")
	do(t, root, `create database "my-app" owner "my-app"`, "")
	do(t, root, `revoke all on database "my-app" from public`, "") // The operator does this too.
	if root, err = as(t, "", "", "my-app"); err != nil {
		t.Fatal(err)
	}
	for _, statement := range firstSQL("my-app") {
		do(t, root, statement, "")
	}
	do(t, root, "alter role isotope login password 'isotope'", "") // The operator does this.
	do(t, root, "create table of_an_extension (x int)", "")
	owner := login(t, "my-app", "owner")
	do(t, owner, `create schema "Odd ""one"; create table "Odd ""one"."a b" (id serial); create table notes (id serial, body text); insert into notes (body) values ('one')`, "")

	isotope := login(t, manager, "isotope")
	do(t, isotope, "select pg_switch_wal()", "")
	give := func(t *testing.T, role string, access v1alpha1.Access, password string, until *time.Time) {
		t.Helper()
		v, err := postgres{}.Verifier(password)
		if err != nil {
			t.Fatal(err)
		}
		if err := grant(ctx, isotope, "my-app", engine.Login{Role: role, Access: access, Verifier: v, ValidUntil: until}, true); err != nil {
			t.Fatal(err)
		}
	}
	soon := time.Now().Add(3 * time.Second)
	give(t, "cred_reads", v1alpha1.AccessReadOnly, "reads", nil)
	give(t, "cred_writes", v1alpha1.AccessReadWrite, "writes", nil)
	give(t, "cred_owns", v1alpha1.AccessOwner, "owns", nil)
	give(t, "cred_person", v1alpha1.AccessOwner, "person", &soon)
	do(t, owner, "create table later (id serial); create schema fresh; create table fresh.leaf (id serial)", "")

	reads, writes, owns := login(t, "cred_reads", "reads"), login(t, "cred_writes", "writes"), login(t, "cred_owns", "owns")
	for _, conn := range []*pgx.Conn{reads, writes} {
		do(t, conn, `select from notes; select from "Odd ""one"."a b"; select from later; select from fresh.leaf`, "")
		do(t, conn, "create table mine (x int)", "permission denied for schema public")
		do(t, conn, "drop table notes", "must be owner")
		do(t, conn, "set role isotope", "permission denied")
		do(t, conn, `set role "my-app"`, "permission denied")
		do(t, conn, "select rolpassword from pg_authid", "permission denied")
		do(t, conn, "select from of_an_extension", "permission denied")
	}
	do(t, writes, `insert into notes (body) values ('two'); update later set id = 2; insert into fresh.leaf default values; insert into "Odd ""one"."a b" default values`, "")
	do(t, reads, "insert into notes (body) values ('three')", "permission denied")
	do(t, reads, "select nextval('notes_id_seq')", "permission denied")
	do(t, owns, "create table made (x int); alter table notes add column more int; create role other", "permission denied to create role")
	do(t, owns, "create table made (x int); alter table notes add column more int", "")
	do(t, owns, "alter role cred_reads password 'x'", "permission denied")
	do(t, owns, "drop role isotope", "permission denied")
	do(t, reads, "select from made", "")                                                                          // An owner's credential makes tables that the others see.
	do(t, owns, "reset role; set role none; create table notes_of_its_own (x int); create schema of_its_own", "") // Under its own name, now.
	do(t, owns, "create table of_its_own.kept (x int); insert into of_its_own.kept values (7)", "")

	t.Run("a new password", func(t *testing.T) {
		give(t, "cred_writes", v1alpha1.AccessReadWrite, "changed", nil)
		if _, err := as(t, "cred_writes", "writes", "my-app"); err == nil {
			t.Error("the old password still works")
		}
		do(t, login(t, "cred_writes", "changed"), "select from notes", "")
		do(t, writes, "select from notes", "") // Who is connected stays so.
	})
	t.Run("the end of a time limit", func(t *testing.T) {
		login(t, "cred_person", "person")
		time.Sleep(time.Until(soon) + time.Second)
		if _, err := as(t, "cred_person", "person", "my-app"); err == nil {
			t.Error("it still works")
		}
	})
	t.Run("revoked alone", func(t *testing.T) {
		for range 2 { // As often as it is asked.
			for _, role := range []string{"cred_owns", "cred_person", "cred_writes"} {
				if err := revoke(ctx, isotope, "my-app", role); err != nil {
					t.Fatalf("%s: %v", role, err)
				}
			}
		}
		for _, conn := range []*pgx.Conn{owns, writes} {
			if err := conn.Ping(ctx); err == nil {
				t.Error("a session goes on")
			}
		}
		if _, err := as(t, "cred_owns", "owns", "my-app"); err == nil {
			t.Error("the password still works")
		}
		do(t, reads, "select from notes; select from made", "")
		do(t, owner, "drop table made, notes_of_its_own; insert into of_its_own.kept values (8)", "")
	})
	t.Run("a session that outlived its role", func(t *testing.T) {
		// As on a replica, where dropping a role ends nothing.
		give(t, "cred_lasts", v1alpha1.AccessOwner, "lasts", nil)
		lasts := login(t, "cred_lasts", "lasts")
		do(t, root, "drop role cred_lasts", "")
		do(t, lasts, "create table after_the_end (x int)", "") // The reason for all this.
		if err := dismiss(ctx, isotope, "cred_lasts"); err != nil {
			t.Fatal(err)
		}
		if lasts.Ping(ctx) == nil {
			t.Error("it goes on")
		}
		do(t, reads, "select from notes", "")
		if err := dismiss(ctx, isotope, "cred_reads"); err == nil || !strings.Contains(err.Error(), "still has the role") {
			t.Errorf("a server that has not heard of it: %v", err)
		}
	})
	var left int
	if err := root.QueryRow(ctx, "select count(*) from pg_roles where rolname like 'cred%'").Scan(&left); err != nil || left != 1 {
		t.Errorf("%d roles are left: %v", left, err)
	}

	t.Run("the operator lists one membership and takes the others away", func(t *testing.T) {
		give(t, "cred_before", v1alpha1.AccessOwner, "one", nil)
		rows, err := root.Query(ctx, "SELECT roleid::regrole::text FROM pg_auth_members WHERE member = 'isotope'::regrole")
		if err != nil {
			t.Fatal(err)
		}
		if member, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || len(member) != 1 || member[0] != keeper {
			t.Errorf("isotope is a member of %v, %v; the operator would take all but %s away", member, err, keeper)
		}
	})

	t.Run("a restored database has no credentials of its source", func(t *testing.T) {
		give(t, "cred_app", v1alpha1.AccessOwner, "one", nil)
		give(t, "cred_reader", v1alpha1.AccessReadOnly, "two", nil)
		roles, err := credentialRoles(ctx, isotope)
		if err != nil {
			t.Fatal(err)
		}
		if err := clean(ctx, isotope, "my-app", roles); err != nil {
			t.Fatal(err)
		}
		var left int
		if err := isotope.QueryRow(ctx, "SELECT count(*) FROM pg_roles WHERE rolname LIKE 'cred%'").Scan(&left); err != nil || left != 0 {
			t.Errorf("%d are left, %v", left, err)
		}
	})

	t.Run("statements of people", func(t *testing.T) {
		p := postgres{
			open: func(context.Context, client.Client, *v1alpha1.Database, string) (*pgx.Conn, error) {
				return as(t, manager, "isotope", "my-app")
			},
			login: func(_ context.Context, _ client.Client, _ *v1alpha1.Database, user, password string, configure func(*pgx.ConnConfig)) (*pgx.Conn, error) {
				config, err := pgx.ParseConfig(server)
				if err != nil {
					return nil, err
				}
				config.User, config.Password, config.Database = user, password, "my-app"
				configure(config)
				return pgx.ConnectConfig(ctx, config)
			},
		}
		db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Name: "my-app"}}
		run := func(access v1alpha1.Access, statement string) (engine.Result, error) {
			return p.Run(ctx, nil, db, engine.Statement{Text: statement, Access: access, Rows: 3, Timeout: 2 * time.Second})
		}
		text := func(r engine.Result) string {
			var out []string
			for _, row := range r.Rows {
				for _, v := range row {
					if v == nil {
						out = append(out, "NULL")
						continue
					}
					out = append(out, *v)
				}
			}
			return strings.Join(out, ",")
		}
		works := func(access v1alpha1.Access, statement, want string, count int64) engine.Result {
			t.Helper()
			r, err := run(access, statement)
			if err != nil || text(r) != want || r.Count != count {
				t.Errorf("%s: got %q, %d rows, %v; want %q and %d", statement, text(r), r.Count, err, want, count)
			}
			return r
		}
		refused := func(access v1alpha1.Access, statement string, kind engine.SQLErrorKind, codes ...string) {
			t.Helper()
			_, err := run(access, statement)
			var wrong *engine.SQLError
			if !errors.As(err, &wrong) || wrong.Kind != kind || !slices.Contains(codes, wrong.Code) {
				t.Errorf("%s: %v", statement, err)
			}
		}
		const reads, writes, owns = v1alpha1.AccessReadOnly, v1alpha1.AccessReadWrite, v1alpha1.AccessOwner
		do(t, owner, "create table shop (id int primary key, what text); insert into shop select n, 'thing ' || n from generate_series(1, 10) n", "")

		r := works(reads, "select id, null as nothing, what from shop where id = 1;", "1,NULL,thing 1", 1)
		if len(r.Columns) != 3 || r.Columns[0] != (engine.Column{Name: "id", Type: "int4"}) || r.Command != "SELECT 1" || r.Cut {
			t.Errorf("%+v", r)
		}
		// Postgres logs none of it, neither whole nor in a message, and nobody can turn that on again.
		for _, access := range []v1alpha1.Access{reads, writes, owns} {
			works(access, "select current_setting('log_min_error_statement'), current_setting('log_min_messages'), current_setting('log_statement')", "panic,fatal,none", 1)
			refused(access, "set log_min_error_statement to error", engine.NotAllowed, "42501")
		}
		if r := works(reads, "select id from shop order by id", "1,2,3", 3); !r.Cut {
			t.Error("it does not say that there is more")
		}
		if r := works(reads, "select id from shop where id < 4 order by id", "1,2,3", 3); r.Cut {
			t.Error("it says that there is more")
		}
		if r := works(reads, "select id from shop where false", "", 0); len(r.Columns) != 1 {
			t.Error("an empty result has no columns")
		}

		// Whoever may only read changes nothing, whatever they write.
		for _, statement := range []string{"insert into shop values (99)", "delete from shop", "drop table shop", "create table mine (x int)", "with gone as (delete from shop returning id) select * from gone",
			"do $$ begin delete from shop; end $$", "select nextval('notes_id_seq')", "explain analyze delete from shop", "select lo_create(0)"} {
			refused(reads, statement, engine.NotAllowed, "25006", "42501")
		}
		refused(reads, "do $$ begin set transaction read write; delete from shop; end $$", engine.Mistaken, "25001")
		// Nor does anybody get at the rights of Isotope or of the owner.
		for _, access := range []v1alpha1.Access{reads, writes, owns} {
			for _, statement := range []string{"set role isotope", "set role isotope_admin", "set session authorization isotope", "do $$ begin reset role; execute 'set role isotope_admin'; end $$",
				"select rolpassword from pg_authid", "alter role isotope password 'x'", "select pg_read_file('/etc/passwd')", "copy shop to program 'id'"} {
				if _, err := run(access, statement); err == nil {
					t.Errorf("%s: it works", statement)
				}
			}
			refused(access, "select 1; select 2", engine.Mistaken, "42601")
			refused(access, "-- a note\n/* and more */ copy shop to stdout", engine.Mistaken, "0A000")
			// The role is its own, and has the right session user.
			if r, err := run(access, "select session_user"); err != nil || !strings.HasPrefix(text(r), guestPrefix) {
				t.Errorf("it runs as %q, %v", text(r), err)
			}
		}
		refused(writes, "create table mine (x int)", engine.NotAllowed, "42501")
		refused(writes, "drop table shop", engine.NotAllowed, "42501")
		refused(owns, "insert into shop values (1)", engine.Mistaken, "23505")

		if r := works(writes, "insert into shop select n from generate_series(11, 20) n returning id", "11,12,13", 10); !r.Cut {
			t.Error("it does not say that there is more")
		}
		works(reads, "select count(*) from shop", "20", 1) // All of it was done, although not all was shown.
		works(owns, "create table made_here (x int)", "", 0)
		works(writes, "insert into made_here values (1)", "", 1)
		do(t, owner, "drop table made_here", "")

		began := time.Now()
		refused(reads, "select pg_sleep(20)", engine.TooLong, "57014")
		refused(writes, "do $$ begin perform set_config('statement_timeout', '0', false); perform pg_sleep(20); end $$", engine.TooLong, "57014")
		if took := time.Since(began); took > 15*time.Second {
			t.Errorf("the limits of 2 seconds took %s", took)
		}
		refused(reads, "select repeat('x', 5000000)", engine.TooLarge, "54000")
		if r, err := run(reads, "select repeat('x', 3000000) from generate_series(1, 3)"); err != nil || !r.Cut || len(r.Rows) != 1 {
			t.Errorf("a large result: %d rows, %v", len(r.Rows), err)
		}

		// One that a server left behind goes with the next statement, and its session too.
		if err := grant(ctx, isotope, "my-app", engine.Login{Role: guestPrefix + "left", Access: reads, Verifier: "x", ValidUntil: new(time.Now().Add(-time.Minute))}, false); err != nil {
			t.Fatal(err)
		}
		var all sync.WaitGroup
		for range 6 {
			all.Go(func() {
				if r, err := run(reads, "select 1"); err != nil || text(r) != "1" {
					t.Errorf("side by side: %v", err)
				}
			})
		}
		all.Wait()
		var left int
		if err := root.QueryRow(ctx, "select count(*) from pg_roles where starts_with(rolname, $1)", guestPrefix).Scan(&left); err != nil || left != 0 {
			t.Errorf("%d roles are left, %v", left, err)
		}

		do(t, owner, `comment on table shop is 'what is for sale'; create index by_what on shop (what); create table sold (shop_id int references shop, at timestamptz not null default now()); create view cheap as select id from shop`, "")
		tables, err := p.Tables(ctx, nil, db, "public", "", 50)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]engine.Table{}
		for _, table := range tables {
			found[table.Name] = table
		}
		shop, sold := found["shop"], found["sold"]
		if shop.Comment != "what is for sale" || !slices.Equal(shop.PrimaryKey, []string{"id"}) || len(shop.Columns) != 2 || shop.Columns[1] != (engine.TableColumn{Name: "what", Type: "text", Nullable: true}) || len(shop.Indexes) != 1 {
			t.Errorf("%+v", shop)
		}
		if len(sold.ForeignKeys) != 1 || sold.Columns[1].Default != "now()" || sold.Columns[1].Nullable || found["cheap"].Kind != "view" {
			t.Errorf("%+v, %+v", sold, found["cheap"])
		}
		if _, ok := found["of_an_extension"]; ok {
			t.Error("it shows what nobody can read")
		}
		if one, err := p.Tables(ctx, nil, db, "", "sold", 50); err != nil || len(one) != 1 {
			t.Errorf("%+v, %v", one, err)
		}
	})

	t.Run("a mark is a commit after the time it says", func(t *testing.T) {
		var before, after string
		if err := isotope.QueryRow(ctx, "SELECT pg_current_wal_insert_lsn()::text").Scan(&before); err != nil {
			t.Fatal(err)
		}
		at, err := mark(ctx, isotope, false)
		if err != nil || time.Since(at).Abs() > time.Minute {
			t.Fatal(at, err)
		}
		if err := isotope.QueryRow(ctx, "SELECT pg_current_wal_insert_lsn()::text").Scan(&after); err != nil || after == before {
			t.Errorf("nothing was committed: %s, %v", after, err)
		}
	})
}
