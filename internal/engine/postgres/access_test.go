package postgres

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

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
		if err := grant(ctx, isotope, "my-app", engine.Login{Role: role, Access: access, Verifier: v, ValidUntil: until}); err != nil {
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
		if err := clean(ctx, isotope, "my-app"); err != nil {
			t.Fatal(err)
		}
		var left int
		if err := isotope.QueryRow(ctx, "SELECT count(*) FROM pg_roles WHERE rolname LIKE 'cred%'").Scan(&left); err != nil || left != 0 {
			t.Errorf("%d are left, %v", left, err)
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
