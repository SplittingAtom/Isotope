package history

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Statement is SQL that somebody ran, or was refused. It never says what came back.
type Statement struct {
	Seq                  int64
	At                   time.Time
	PersonID, PersonName string
	Agent, TokenID       string
	Project, Database    string
	// Access that it ran with, or empty when it did not run.
	Access string
	// Text without passwords.
	Text string
	// Outcome is "started" until there is one, then "done", "refused" or "failed".
	Outcome, Message string
	// Rows it returned or changed, and whether more were left out of the answer.
	Rows int64
	Cut  bool
	Took time.Duration
}

// BeginStatement records a statement before it runs, and returns its Seq.
func (s *Store) BeginStatement(ctx context.Context, r Statement) (int64, error) {
	var seq int64
	err := s.pool.QueryRow(ctx, `INSERT INTO statements (at, person_id, person_name, agent, token_id, project, database, access, statement, outcome, message, row_count, cut, took_ms)
		VALUES (now(), $1, $2, $3, $4, $5, $6, $7, $8, 'started', '', 0, false, 0) RETURNING seq`,
		r.PersonID, r.PersonName, r.Agent, r.TokenID, r.Project, r.Database, r.Access, r.Text).Scan(&seq)
	return seq, err
}

// EndStatement records what became of it.
func (s *Store) EndStatement(ctx context.Context, r Statement) error {
	_, err := s.pool.Exec(ctx, "UPDATE statements SET outcome = $2, message = $3, row_count = $4, cut = $5, took_ms = $6 WHERE seq = $1",
		r.Seq, r.Outcome, r.Message, r.Rows, r.Cut, float64(r.Took.Microseconds())/1000)
	return err
}

// Statements lists them, latest first: everybody's, or those of one person.
func (s *Store) Statements(ctx context.Context, p Page, person string) ([]Statement, error) {
	rows, err := s.pool.Query(ctx, `SELECT seq, at, person_id, person_name, agent, token_id, project, database, access, statement, outcome, message, row_count, cut, took_ms FROM statements
		WHERE ($1 = '' OR project = $1) AND ($2 = '' OR database = $2) AND ($3 = 0 OR seq < $3) AND ($5 = '' OR person_id = $5) ORDER BY seq DESC LIMIT $4`, p.Project, p.Database, p.Before, p.Limit, person)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (r Statement, err error) {
		var took float64
		err = row.Scan(&r.Seq, &r.At, &r.PersonID, &r.PersonName, &r.Agent, &r.TokenID, &r.Project, &r.Database, &r.Access, &r.Text, &r.Outcome, &r.Message, &r.Rows, &r.Cut, &took)
		r.Took = time.Duration(took * float64(time.Millisecond))
		return r, err
	})
}
