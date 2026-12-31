package postgres

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

const (
	// guestPrefix is of the roles that statements of people run under. Each run has its own, which
	// goes when the run ends. A role that several shared could end the others' sessions, read what
	// they run, and change the password for all of them. And a statement in a session of Isotope's
	// own could take back Isotope's rights with RESET ROLE.
	guestPrefix = "isotope_sql_"
	// mostBytes is how much of a result is returned, and the most that a single row may have.
	mostBytes = 4 << 20
	// grace is what a run may take beyond its limit before it is given up from this side.
	grace = 5 * time.Second
	// leftFor is how long after its end a role that was left behind is removed.
	leftFor = time.Minute
)

// copying is what a client would have to send or take rows for.
var copying = regexp.MustCompile(`(?is)^(?:\s+|--[^\n]*(?:\n|$)|/\*.*?\*/)*copy\b`)

// Redact takes the passwords out of a statement.
func (postgres) Redact(statement string) string { return hush(statement) }

// Run runs one statement of a person on the primary, with no more rights than their access.
func (p postgres) Run(ctx context.Context, c client.Client, db *v1alpha1.Database, s engine.Statement) (engine.Result, error) {
	if copying.MatchString(s.Text) {
		return engine.Result{}, &engine.SQLError{Kind: engine.Mistaken, Code: "0A000", Message: "COPY needs a client that sends or takes the rows. Use INSERT or SELECT here."}
	}
	var out engine.Result
	err := p.asGuest(ctx, c, db, s.Access, s.Timeout, func(ctx context.Context, session *pgx.Conn) (err error) {
		conn := session.PgConn()
		if s.Access == v1alpha1.AccessReadOnly {
			// Nothing in one statement can leave this again.
			if _, err := conn.Exec(ctx, "BEGIN READ ONLY").ReadAll(); err != nil {
				return err
			}
		}
		out, err = run(ctx, conn, s)
		return err
	})
	return out, err
}

// asGuest gives a role with an access to somebody's session, for as long as that lasts.
func (p postgres) asGuest(ctx context.Context, c client.Client, db *v1alpha1.Database, access v1alpha1.Access, limit time.Duration, use func(context.Context, *pgx.Conn) error) error {
	password, role, until := rand.Text(), guestPrefix+strings.ToLower(rand.Text()[:16]), time.Now().Add(limit+grace+leftFor)
	check, err := p.Verifier(password)
	if err != nil {
		return err
	}
	keeping, err := p.open(ctx, c, db, "")
	if err != nil {
		return err
	}
	defer func() { _ = keeping.Close(context.WithoutCancel(ctx)) }()
	if err := removeGuests(ctx, keeping, inside(db)); err != nil {
		return err
	}
	if err := grant(ctx, keeping, inside(db), engine.Login{Role: role, Access: access, Verifier: check, ValidUntil: &until}, false); err != nil {
		return err
	}
	defer func() {
		// Whoever asked may have gone away. The role goes all the same, and what still runs with it.
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*grace)
		defer cancel()
		_ = revoke(end, keeping, inside(db), role) // What is left is removed by a later run.
	}()
	configure := func(config *pgx.ConnConfig) {
		config.RuntimeParams = map[string]string{"application_name": "isotope-sql", "client_encoding": "UTF8", "statement_timeout": strconv.FormatInt(limit.Milliseconds(), 10), "idle_in_transaction_session_timeout": "10s"}
		if access == v1alpha1.AccessReadOnly {
			config.RuntimeParams["default_transaction_read_only"] = "on"
		}
		config.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
			f := pgproto3.NewFrontend(r, w)
			f.SetMaxBodyLen(mostBytes)
			return f
		}
	}
	conn, err := p.login(ctx, c, db, role, password, configure)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	ctx, cancel := context.WithTimeout(ctx, limit+grace)
	defer cancel()
	return use(ctx, conn)
}

// removeGuests removes roles that were left behind, by a run whose server stopped in the middle.
func removeGuests(ctx context.Context, conn *pgx.Conn, database string) error {
	rows, err := conn.Query(ctx, "SELECT rolname FROM pg_roles WHERE starts_with(rolname, $1) AND rolvaliduntil < now() LIMIT 20", guestPrefix)
	if err != nil {
		return err
	}
	left, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, role := range left {
		if err := revoke(ctx, conn, database, role); err != nil && !isCode(err, "42704", "XX000") { // Another run may do the same.
			return err
		}
	}
	return nil
}

func isCode(err error, codes ...string) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		for _, code := range codes {
			if pg.Code == code {
				return true
			}
		}
	}
	return false
}

// run sends one statement, in the way of the protocol that takes no second one, and reads as much
// of the result as may be returned.
func run(ctx context.Context, conn *pgconn.PgConn, s engine.Statement) (engine.Result, error) {
	started, read, types := time.Now(), 0, pgtype.NewMap()
	out := engine.Result{Columns: []engine.Column{}, Rows: [][]*string{}}
	reader := conn.ExecParams(ctx, s.Text, nil, nil, nil, nil)
	for reader.NextRow() {
		if len(out.Rows) == 0 {
			out.Columns = columns(reader.FieldDescriptions(), types)
		}
		values := reader.Values()
		size := 0
		for _, v := range values {
			size += len(v)
		}
		if out.Cut = out.Cut || len(out.Rows) >= s.Rows || read+size > mostBytes; out.Cut {
			if s.Access != v1alpha1.AccessReadOnly {
				continue // It may be changing something, and has to come to its end for that.
			}
			out.Took, out.Count = time.Since(started), int64(len(out.Rows))
			out.Command = "SELECT " + strconv.FormatInt(out.Count, 10)
			_ = conn.Conn().Close() // The rest is not wanted.
			return out, nil
		}
		read += size
		row := make([]*string, len(values))
		for i, v := range values {
			if v != nil {
				text := strings.ToValidUTF8(string(v), "\uFFFD")
				row[i] = &text
			}
		}
		out.Rows = append(out.Rows, row)
	}
	if len(out.Rows) == 0 {
		out.Columns = columns(reader.FieldDescriptions(), types)
	}
	tag, err := reader.Close()
	if err != nil {
		return engine.Result{}, explained(err, s.Timeout)
	}
	out.Took, out.Command, out.Count = time.Since(started), tag.String(), tag.RowsAffected()
	return out, nil
}

func columns(fields []pgconn.FieldDescription, types *pgtype.Map) []engine.Column {
	out := make([]engine.Column, len(fields))
	for i, f := range fields {
		out[i].Name = f.Name
		if t, ok := types.TypeForOID(f.DataTypeOID); ok {
			out[i].Type = t.Name
		}
	}
	return out
}

// explained tells what a statement got wrong from what is wrong with the database.
func explained(err error, limit time.Duration) error {
	var pg *pgconn.PgError
	var large *pgproto3.ExceededMaxBodyLenErr
	switch {
	case errors.As(err, &large):
		return &engine.SQLError{Kind: engine.TooLarge, Code: "54000", Message: fmt.Sprintf("A single row is larger than the %d MiB that can be returned here. Choose fewer columns, or a part of a large value.", mostBytes>>20)}
	case errors.Is(err, context.DeadlineExceeded):
		return tooLong(limit)
	case !errors.As(err, &pg):
		return err
	case pg.Code == "57014": // Nobody but the time limit cancels it.
		return tooLong(limit)
	case strings.HasPrefix(pg.Code, "57") || strings.HasPrefix(pg.Code, "08") || strings.HasPrefix(pg.Code, "53"):
		return err // The server stops, or has no room.
	}
	kind := engine.Mistaken
	if pg.Code == "25006" || pg.Code == "42501" {
		kind = engine.NotAllowed
	}
	return &engine.SQLError{Kind: kind, Code: pg.Code, Message: hush(pg.Message), Detail: hush(pg.Detail), Hint: hush(pg.Hint), Position: int(pg.Position)}
}

func tooLong(limit time.Duration) error {
	return &engine.SQLError{Kind: engine.TooLong, Code: "57014", Message: fmt.Sprintf("It was stopped at the time limit of %s.", limit)}
}

// schemaSQL has everything that somebody who writes SQL has to know, as far as they may read it.
const schemaSQL = `
SELECT n.nspname AS schema, c.relname AS name,
  CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized view' WHEN 'f' THEN 'foreign table' ELSE 'table' END AS kind,
  coalesce(obj_description(c.oid, 'pg_class'), '') AS comment, greatest(c.reltuples, 0)::bigint AS estimated,
  coalesce((SELECT json_agg(json_strip_nulls(json_build_object('name', a.attname, 'type', format_type(a.atttypid, a.atttypmod), 'nullable', NOT a.attnotnull,
      'default', pg_get_expr(d.adbin, d.adrelid), 'comment', col_description(c.oid, a.attnum))) ORDER BY a.attnum)
    FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped), '[]') AS columns,
  coalesce((SELECT array_agg(a.attname::text ORDER BY k.place) FROM pg_index i CROSS JOIN unnest(i.indkey::smallint[]) WITH ORDINALITY k(number, place)
    JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.number WHERE i.indrelid = c.oid AND i.indisprimary AND k.place <= i.indnkeyatts), '{}') AS key,
  coalesce((SELECT array_agg(pg_get_constraintdef(o.oid) ORDER BY o.conname) FROM pg_constraint o WHERE o.conrelid = c.oid AND o.contype = 'f'), '{}') AS links,
  coalesce((SELECT array_agg(pg_get_indexdef(i.indexrelid) ORDER BY i.indexrelid) FROM pg_index i WHERE i.indrelid = c.oid AND NOT i.indisprimary), '{}') AS indexes
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition AND n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
  AND NOT EXISTS (SELECT FROM pg_depend e WHERE e.classid = 'pg_class'::regclass AND e.objid = c.oid AND e.deptype = 'e')
  AND has_schema_privilege(n.oid, 'USAGE') AND (has_table_privilege(c.oid, 'SELECT') OR has_any_column_privilege(c.oid, 'SELECT'))
  AND ($1 = '' OR n.nspname = $1) AND ($2 = '' OR c.relname = $2)
ORDER BY n.nspname, c.relname LIMIT $3`

// Tables are what somebody may read in a database.
func (p postgres) Tables(ctx context.Context, c client.Client, db *v1alpha1.Database, schema, name string, limit int) ([]engine.Table, error) {
	out := []engine.Table{}
	err := p.asGuest(ctx, c, db, v1alpha1.AccessReadOnly, 30*time.Second, func(ctx context.Context, conn *pgx.Conn) error {
		rows, err := conn.Query(ctx, schemaSQL, schema, name, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (engine.Table, error) {
			t := engine.Table{Columns: []engine.TableColumn{}}
			err := row.Scan(&t.Schema, &t.Name, &t.Kind, &t.Comment, &t.EstimatedRows, &t.Columns, &t.PrimaryKey, &t.ForeignKeys, &t.Indexes)
			return t, err
		})
		return err
	})
	return out, err
}
