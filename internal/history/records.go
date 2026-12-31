package history

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// ErrNone means there is no such record.
var ErrNone = errors.New("there is no such record")

// Operation is a finished operation.
type Operation struct {
	// Seq orders the records; a later one is higher.
	Seq               int64
	Name, Project     string
	Database          string
	Type              v1alpha1.OperationType
	Requester         v1alpha1.Requester
	Phase             v1alpha1.OperationPhase
	Message           string
	Steps             []v1alpha1.OperationStep
	StartedAt, Finish *time.Time
}

// Entry is one action of a person or an agent, whether it was allowed or not.
type Entry struct {
	Seq                  int64
	At                   time.Time
	PersonID, PersonName string
	// Agent that acted for the person, or empty. TokenID is the access token it used.
	Agent, TokenID string
	// Action is the operationId in the API's description, such as "delete-database".
	Action                    string
	Project, Database, Target string
	// Detail says what was changed, without a secret.
	Detail string
	// Operation the action started, or empty.
	Operation string
	// Outcome is "started" until the action has an answer, then "done", "refused" or "failed".
	Outcome, Message string
}

// Page asks for records, latest first.
type Page struct {
	// Project and Database narrow it, when they are set.
	Project, Database string
	// Before is the Seq to go on from, or 0.
	Before int64
	Limit  int
}

// SaveOperation keeps a finished operation. Saving it again changes nothing.
func (s *Store) SaveOperation(ctx context.Context, o Operation) error {
	if o.Steps == nil {
		o.Steps = []v1alpha1.OperationStep{}
	}
	// The end of a superuser credential by its time is no action of anybody, and is in the audit
	// trail all the same.
	_, err := s.pool.Exec(ctx, `WITH saved AS (INSERT INTO operations (name, project, database, type, requester_kind, requester_id, requester_name, agent, phase, message, steps, started_at, finished_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) ON CONFLICT DO NOTHING RETURNING *)
		INSERT INTO audit (at, person_id, person_name, agent, token_id, action, project, database, target, detail, operation, outcome, message)
		SELECT coalesce(finished_at, now()), '', requester_name, '', '', 'end-superuser-credential', project, database, '', message, name, 'done', '' FROM saved
		WHERE type = 'superuser-end' AND requester_kind = 'system'`,
		o.Name, o.Project, o.Database, string(o.Type), o.Requester.Kind, o.Requester.ID, o.Requester.Name, o.Requester.Agent, string(o.Phase), o.Message, o.Steps, o.StartedAt, o.Finish)
	return err
}

const operationColumns = "seq, name, project, database, type, requester_kind, requester_id, requester_name, agent, phase, message, steps, started_at, finished_at"

func scanOperation(row pgx.CollectableRow) (Operation, error) {
	var o Operation
	err := row.Scan(&o.Seq, &o.Name, &o.Project, &o.Database, &o.Type, &o.Requester.Kind, &o.Requester.ID, &o.Requester.Name, &o.Requester.Agent, &o.Phase, &o.Message, &o.Steps, &o.StartedAt, &o.Finish)
	return o, err
}

const narrowed = " WHERE ($1 = '' OR project = $1) AND ($2 = '' OR database = $2) AND ($3 = 0 OR seq < $3) ORDER BY seq DESC LIMIT $4"

// Operations lists finished operations, latest first.
func (s *Store) Operations(ctx context.Context, p Page) ([]Operation, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+operationColumns+" FROM operations"+narrowed, p.Project, p.Database, p.Before, p.Limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanOperation)
}

// Operation finds a finished operation, or fails with ErrNone.
func (s *Store) Operation(ctx context.Context, project, name string) (Operation, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+operationColumns+" FROM operations WHERE project = $1 AND name = $2", project, name)
	if err != nil {
		return Operation{}, err
	}
	o, err := pgx.CollectExactlyOneRow(rows, scanOperation)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, ErrNone
	}
	return o, err
}

// Begin records an action before it is done, and returns the entry's Seq.
func (s *Store) Begin(ctx context.Context, e Entry) (int64, error) {
	var seq int64
	err := s.pool.QueryRow(ctx, `INSERT INTO audit (at, person_id, person_name, agent, token_id, action, project, database, target, detail, operation, outcome, message)
		VALUES (now(), $1, $2, $3, $4, $5, $6, $7, $8, '', '', 'started', '') RETURNING seq`,
		e.PersonID, e.PersonName, e.Agent, e.TokenID, e.Action, e.Project, e.Database, e.Target).Scan(&seq)
	return seq, err
}

// End records what became of it.
func (s *Store) End(ctx context.Context, e Entry) error {
	_, err := s.pool.Exec(ctx, "UPDATE audit SET project = $2, database = $3, target = $4, detail = $5, operation = $6, outcome = $7, message = $8 WHERE seq = $1",
		e.Seq, e.Project, e.Database, e.Target, e.Detail, e.Operation, e.Outcome, e.Message)
	return err
}

// Audit lists actions, latest first.
func (s *Store) Audit(ctx context.Context, p Page) ([]Entry, error) {
	rows, err := s.pool.Query(ctx, "SELECT seq, at, person_id, person_name, agent, token_id, action, project, database, target, detail, operation, outcome, message FROM audit"+narrowed, p.Project, p.Database, p.Before, p.Limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (e Entry, err error) {
		err = row.Scan(&e.Seq, &e.At, &e.PersonID, &e.PersonName, &e.Agent, &e.TokenID, &e.Action, &e.Project, &e.Database, &e.Target, &e.Detail, &e.Operation, &e.Outcome, &e.Message)
		return e, err
	})
}

// Prune removes what is older than the times given.
func (s *Store) Prune(ctx context.Context, audit, operations, statements time.Time) error {
	if _, err := s.pool.Exec(ctx, "DELETE FROM statements WHERE at < $1", statements); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, "DELETE FROM audit WHERE at < $1", audit); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, "DELETE FROM operations WHERE finished_at < $1", operations)
	return err
}
