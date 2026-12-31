package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
)

// atOnce is how many statements of people run in one database at the same time, for each replica of
// the API. Applications need the connections more.
const atOnce = 4

// NewStatement is SQL to run.
type NewStatement struct {
	Statement    string `json:"statement" minLength:"1" maxLength:"100000" doc:"One statement of SQL."`
	AllowChanges bool   `json:"allowChanges,omitempty" doc:"Lets it change the database, as far as you may. Without, it can only read."`
	MaxRows      int    `json:"maxRows,omitempty" minimum:"1" doc:"How many rows to return. Left out, as many as the installation allows."`
}

// SQLResult is what came back.
type SQLResult struct {
	Columns   []SQLColumn `json:"columns" nullable:"false"`
	Rows      []SQLRow    `json:"rows" nullable:"false" doc:"The values of each row as Postgres writes them, in the order of the columns."`
	Truncated bool        `json:"truncated" doc:"Whether there was more than was returned."`
	Message   string      `json:"message,omitempty" doc:"What was left out, for people."`
	Command   string      `json:"command" example:"UPDATE 3" doc:"What was done, as Postgres says it."`
	RowCount  int64       `json:"rowCount" doc:"How many rows it returned or changed. When the result of a read was cut short, how many are here."`
	Took      float64     `json:"durationMilliseconds"`
	Access    string      `json:"access" enum:"read-only,read-write,owner" doc:"The access that it ran with."`
	Limits    SQLLimits   `json:"limits"`
}

// SQLColumn of a result.
type SQLColumn struct {
	Name string `json:"name"`
	Type string `json:"type,omitempty" example:"int4"`
}

// SQLRow has a value for each column, and null where there is none.
type SQLRow []*string

// Schema says that a value can be null, which the library cannot tell by itself.
func (SQLRow) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeArray, Items: &huma.Schema{Type: huma.TypeString, Nullable: true}}
}

// SQLLimits are those that a statement ran under.
type SQLLimits struct {
	MaxRows        int `json:"maxRows"`
	TimeoutSeconds int `json:"timeoutSeconds"`
}

// Statement is the record of one.
type Statement struct {
	At        time.Time `json:"at"`
	Person    Owner     `json:"person"`
	Agent     string    `json:"agent,omitempty" doc:"What acted for the person, if they did not act themselves."`
	TokenID   string    `json:"tokenId,omitempty"`
	Project   string    `json:"project"`
	Database  string    `json:"database"`
	Statement string    `json:"statement" doc:"Without passwords."`
	Access    string    `json:"access,omitempty" enum:"read-only,read-write,owner" doc:"The access that it had. Left out when it was not allowed to run."`
	Outcome   string    `json:"outcome" enum:"started,done,refused,failed"`
	Message   string    `json:"message,omitempty"`
	RowCount  int64     `json:"rowCount" doc:"How many rows it returned or changed."`
	Truncated bool      `json:"truncated,omitempty"`
	Took      float64   `json:"durationMilliseconds"`
}

// DatabaseSchema is what somebody who writes SQL has to know.
type DatabaseSchema struct {
	Tables    []engine.Table `json:"tables" nullable:"false"`
	Truncated bool           `json:"truncated" doc:"Whether there are more. Ask for one schema or one table then."`
}

// tablesShown is how many tables are described at once.
const tablesShown = 300

// sqlAccess is what a caller may do with SQL in a database, or empty for nothing.
func sqlAccess(who identity.Principal, p *v1alpha1.Project, db *v1alpha1.Database) v1alpha1.Access {
	target := identity.Target{Project: p.Name, Groups: p.Spec.Groups, Database: db.Name, CreatedBy: db.Annotations[AnnotationCreatedBy]}
	switch {
	case !who.May(identity.RunSQL, target):
		return ""
	case who.May(identity.ManageDatabase, target):
		return v1alpha1.AccessOwner // They can give themselves a credential that may as much.
	case who.ReadOnly || who.Limits != nil && who.Limits.ReadOnly:
		return v1alpha1.AccessReadOnly
	}
	for _, email := range db.Spec.SQLWriters {
		if email != "" && strings.EqualFold(email, who.Person.Email) {
			return v1alpha1.AccessReadWrite
		}
	}
	return v1alpha1.AccessReadOnly
}

// taken counts what runs in each database.
type taken struct {
	mu  sync.Mutex
	now map[string]int
}

func (t *taken) take(name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.now[name] >= atOnce {
		return false
	}
	t.now[name]++
	return true
}

func (t *taken) give(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.now[name]--; t.now[name] == 0 {
		delete(t.now, name)
	}
}

func (s *server) sql(api huma.API) {
	add(api, s, "databases", runSQL, http.MethodPost, "/projects/{project}/databases/{database}/sql", "Run one statement of SQL, within the limits of the installation. Every statement is recorded", http.StatusOK,
		func(ctx context.Context, in *struct {
			OnDatabase
			Body NewStatement
		}) (*body[SQLResult], error) {
			return s.run(ctx, in.OnDatabase, in.Body)
		})
	add(api, s, "databases", "describe-schema", http.MethodGet, "/projects/{project}/databases/{database}/schema", "The tables and views of a database, with their columns, keys and indexes", http.StatusOK,
		func(ctx context.Context, in *struct {
			OnDatabase
			Schema string `query:"schema" doc:"Only this schema."`
			Table  string `query:"table" doc:"Only tables and views of this name."`
		}) (*body[DatabaseSchema], error) {
			db, e, err := s.running(ctx, in.OnDatabase)
			if err != nil {
				return nil, err
			}
			p, err := s.in(ctx, in.Project, identity.View, db)
			if err != nil {
				return nil, err
			}
			if sqlAccess(caller(ctx), p, db) == "" {
				return nil, s.forbidden(caller(ctx), p.Spec.Groups, identity.RunSQL)
			}
			release, err := s.place(db)
			if err != nil {
				return nil, err
			}
			defer release()
			tables, err := e.Tables(ctx, s.Client, db, in.Schema, in.Table, tablesShown+1)
			if err != nil {
				return nil, s.silent(ctx, db, err)
			}
			out := DatabaseSchema{Tables: tables, Truncated: len(tables) > tablesShown}
			out.Tables = tables[:min(len(tables), tablesShown)]
			return &body[DatabaseSchema]{out}, nil
		})
	add(api, s, "databases", "list-statements", http.MethodGet, "/projects/{project}/statements", "The SQL that people and agents ran here, latest first: everybody's for an owner of the project or, of one database, for whoever manages it, and your own otherwise", http.StatusOK,
		func(ctx context.Context, in *struct {
			InProject
			Paging
			Database string `query:"database" doc:"Only that in this database."`
		}) (*body[page[Statement]], error) {
			database, err := s.narrow(ctx, in.Project, in.Database)
			if err != nil {
				return nil, err
			}
			p, err := s.in(ctx, in.Project, identity.View, nil)
			if err != nil {
				return nil, err
			}
			who := caller(ctx)
			person, target := who.Person.ID, identity.Target{Project: p.Name, Groups: p.Spec.Groups, Database: database}
			if who.RoleIn(p.Spec.Groups) >= identity.RoleOwner {
				person = ""
			} else if database != "" {
				// Of a database that is gone nobody but an owner is known to have managed it.
				if db, err := s.database(ctx, p.Name, database, identity.View); err == nil {
					target.CreatedBy = db.Annotations[AnnotationCreatedBy]
					if who.RoleIn(p.Spec.Groups) >= identity.RoleMember && target.CreatedBy == who.Person.ID {
						person = ""
					}
				}
			}
			found, err := s.History.Statements(ctx, in.of(in.Project, database), person)
			if err != nil {
				return nil, s.noHistory(err)
			}
			return &body[page[Statement]]{paged(in.Paging, found, func(r history.Statement) int64 { return r.Seq }, statementOf)}, nil
		})
}

func statementOf(r history.Statement) Statement {
	return Statement{r.At.UTC(), Owner{r.PersonID, r.PersonName}, r.Agent, r.TokenID, r.Project, r.Database, r.Text, r.Access, r.Outcome, r.Message, r.Rows, r.Cut, milliseconds(r.Took)}
}

// place is one of the few that a database has for the statements of people.
func (s *server) place(db *v1alpha1.Database) (func(), error) {
	name := db.Namespace + "/" + db.Name
	if !s.taken.take(name) {
		e := refuse(http.StatusConflict, "%d statements of people run in the database %q already, and it takes no more at once; try again when one has ended", atOnce, db.Name)
		e.Detail.Code = "busy"
		return nil, e
	}
	return func() { s.taken.give(name) }, nil
}

func (s *server) silent(ctx context.Context, db *v1alpha1.Database, err error) *Error {
	s.log.WarnContext(ctx, "a database does not answer", "namespace", db.Namespace, "database", db.Name, "error", err)
	return refuse(http.StatusServiceUnavailable, "the database %q does not answer now; try again in a moment", db.Name)
}

// run records a statement, runs it and records what became of it.
func (s *server) run(ctx context.Context, on OnDatabase, in NewStatement) (*body[SQLResult], error) {
	db, err := s.database(ctx, on.Project, on.Database, identity.View)
	if err != nil {
		return nil, err
	}
	p, err := s.in(ctx, on.Project, identity.View, db)
	if err != nil {
		return nil, err
	}
	e, err := s.Engines.For(db)
	if err != nil {
		return nil, err
	}
	if strings.Contains(in.Statement, "\x00") || strings.TrimSpace(in.Statement) == "" {
		return nil, badField("statement", "give one statement of SQL, as text")
	}
	who := caller(ctx)
	may := sqlAccess(who, p, db)
	access := may
	if may != "" && !in.AllowChanges {
		access = v1alpha1.AccessReadOnly
	}
	record := history.Statement{PersonID: who.Person.ID, PersonName: who.Person.Name, Agent: who.Agent, TokenID: who.TokenID, Project: p.Name, Database: db.Name, Access: string(access), Text: e.Redact(in.Statement)}
	if record.Seq, err = s.History.BeginStatement(ctx, record); err != nil {
		s.log.Error("a statement was refused because it cannot be recorded", "error", err)
		return nil, refuse(http.StatusServiceUnavailable, "no SQL can be run here right now, because every statement is recorded and the history cannot be written; databases are not affected; try again shortly")
	}
	out, note, err := s.execute(ctx, on, in, e, p, may, access)
	switch refused := new(Error); {
	case err == nil:
		record.Outcome, record.Rows, record.Cut, record.Took = "done", out.RowCount, out.Truncated, time.Duration(out.Took*float64(time.Millisecond))
	case errors.As(err, &refused) && refused.status < http.StatusInternalServerError:
		record.Outcome, record.Message = "refused", note
	default:
		record.Outcome, record.Message = "failed", note
	}
	// Whoever asked may have gone away. The record is made all the same.
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.History.EndStatement(end, record); err != nil {
		s.log.Error("the outcome of a statement was not recorded", "statement", record.Seq, "outcome", record.Outcome, "error", err)
	}
	if s.LogAudit {
		s.log.Info("statement", "record", "statement", "person_id", record.PersonID, "person", record.PersonName, "agent", record.Agent, "token_id", record.TokenID, "project", record.Project, "database", record.Database,
			"access", record.Access, "statement", record.Text, "outcome", record.Outcome, "message", record.Message, "rows", record.Rows, "truncated", record.Cut, "duration_ms", record.Took.Milliseconds())
	}
	if err != nil {
		return nil, err
	}
	return &body[SQLResult]{out}, nil
}

// execute runs a statement. The note is for the record. It never has the words of Postgres, which
// quote what is in the database.
func (s *server) execute(ctx context.Context, on OnDatabase, in NewStatement, e engine.Engine, p *v1alpha1.Project, may, access v1alpha1.Access) (SQLResult, string, error) {
	fail := func(err *Error) (SQLResult, string, error) { return SQLResult{}, err.Error(), err }
	who := caller(ctx)
	switch {
	case may == "":
		return fail(s.forbidden(who, p.Spec.Groups, identity.RunSQL))
	case in.AllowChanges && may == v1alpha1.AccessReadOnly:
		if who.ReadOnly || who.Limits != nil && who.Limits.ReadOnly {
			return fail(s.forbidden(who, p.Spec.Groups, identity.RunSQL))
		}
		return fail(noWrites(on.Database))
	}
	limits, err := s.limits(ctx)
	if err != nil {
		return SQLResult{}, "Isotope failed.", err
	}
	most, patience := int(*limits.Status.InForce.SQLMaxRows), int(*limits.Status.InForce.SQLTimeoutSeconds)
	if in.MaxRows > most {
		return fail(badField("maxRows", "at most %d rows are returned, and %d were asked for; a platform administrator can change the limit", most, in.MaxRows))
	}
	if in.MaxRows > 0 {
		most = in.MaxRows
	}
	db, _, err := s.running(ctx, on)
	if refused := new(Error); errors.As(err, &refused) {
		return fail(refused)
	} else if err != nil {
		return SQLResult{}, "Isotope failed.", err
	}
	release, err := s.place(db)
	if refused := new(Error); errors.As(err, &refused) {
		return fail(refused)
	}
	defer release()
	got, err := e.Run(ctx, s.Client, db, engine.Statement{Text: in.Statement, Access: access, Rows: most, Timeout: time.Duration(patience) * time.Second})
	wrong := new(engine.SQLError)
	switch {
	case errors.As(err, &wrong):
		return SQLResult{}, noteOf(wrong), said(wrong, on.Database, may, access)
	case err != nil && access != v1alpha1.AccessReadOnly:
		s.log.WarnContext(ctx, "a statement was lost", "project", on.Project, "database", on.Database, "error", err)
		return SQLResult{}, "The connection was lost. It is not known whether anything changed.", refuse(http.StatusServiceUnavailable, "the connection to the database %q was lost, so it is not known whether the statement changed anything; look before you run it again", on.Database)
	case err != nil:
		return SQLResult{}, "The database did not answer.", s.silent(ctx, db, err)
	}
	out := SQLResult{Columns: make([]SQLColumn, len(got.Columns)), Rows: make([]SQLRow, len(got.Rows)), Truncated: got.Cut, Command: got.Command, RowCount: got.Count, Took: milliseconds(got.Took), Access: string(access), Limits: SQLLimits{most, patience}}
	for i, c := range got.Columns {
		out.Columns[i] = SQLColumn(c)
	}
	for i, r := range got.Rows {
		out.Rows[i] = r
	}
	if got.Cut {
		out.Message = "There is more. The result was cut short after " + rows(len(got.Rows)) + ", at the most that is returned at once."
		if len(got.Rows) < most {
			out.Message = "There is more. The result was cut short after " + rows(len(got.Rows)) + ", because of its size. Choose fewer columns to see more rows."
		}
	}
	return out, "", nil
}

func rows(n int) string {
	if n == 1 {
		return "1 row"
	}
	return strconv.Itoa(n) + " rows"
}

func noWrites(database string) *Error {
	return refuse(http.StatusForbidden, "you may only read in the database %q; whoever manages it can let you change data too, by adding your email address to those who may write with SQL", database)
}

func noteOf(e *engine.SQLError) string {
	switch e.Kind {
	case engine.TooLong:
		return "It was stopped at the time limit."
	case engine.TooLarge:
		return "A row was too large to return."
	case engine.NotAllowed:
		return "Postgres did not allow it, with error " + e.Code + "."
	case engine.Mistaken:
	}
	return "Postgres refused it with error " + e.Code + "."
}

// said tells somebody what Postgres said about their statement.
func said(e *engine.SQLError, database string, may, access v1alpha1.Access) *Error {
	message := strings.TrimSuffix(e.Message, ".")
	for _, more := range []string{e.Detail, e.Hint} {
		if more != "" {
			message += ". " + strings.TrimSuffix(more, ".")
		}
	}
	switch {
	case e.Kind == engine.NotAllowed && access == v1alpha1.AccessReadOnly && may == v1alpha1.AccessReadOnly:
		out := noWrites(database)
		out.Detail.Message = "Postgres refused this: " + message + ". If it was to change something: " + out.Detail.Message
		return out
	case e.Kind == engine.NotAllowed && access == v1alpha1.AccessReadOnly:
		return refuse(http.StatusForbidden, "Postgres refused this: %s. It ran read-only. You may change this database: run it again with changes allowed", message)
	case e.Kind == engine.NotAllowed && access == v1alpha1.AccessReadWrite:
		return refuse(http.StatusForbidden, "Postgres refused this: %s. You may change data in this database, and not its tables; whoever manages it can", message)
	case e.Kind == engine.NotAllowed:
		return refuse(http.StatusForbidden, "Postgres refused this: %s", message)
	case e.Kind == engine.TooLong:
		return refuse(http.StatusUnprocessableEntity, "%s. Make it do less, or ask a platform administrator for a longer limit", message)
	}
	out := badField("statement", "%s", message)
	out.Detail.Position = e.Position
	return out
}
