package engine

import (
	"fmt"
	"time"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// Statement is SQL that a person wrote, or an agent for them.
type Statement struct {
	Text string
	// Access is what it may do. Read-only holds whatever the statement says.
	Access v1alpha1.Access
	// Rows is how many to return at most, and Timeout how long it may take.
	Rows    int
	Timeout time.Duration
}

// Result is what a statement returned. It is what the database holds, so it goes to whoever asked
// and nowhere else.
type Result struct {
	Columns []Column
	// Rows have each value as Postgres writes it, or nil for NULL.
	Rows [][]*string
	// Cut is set when there were more, or larger, rows than may be returned.
	Cut bool
	// Command is what it did, such as "INSERT 0 3", and Count how many rows it returned or changed.
	Command string
	Count   int64
	// Took is how long it ran, without connecting.
	Took time.Duration
}

// Column of a result.
type Column struct{ Name, Type string }

// SQLError is why a database did not do what a statement asks. Message, Detail and Hint are the
// database's words, and can quote what is in it.
type SQLError struct {
	Kind                  SQLErrorKind
	Code                  string
	Message, Detail, Hint string
	// Position in the statement, in characters from 1, or 0.
	Position int
}

func (e *SQLError) Error() string { return fmt.Sprintf("%s (%s)", e.Message, e.Code) }

// SQLErrorKind tells the refusals apart that need words of their own.
type SQLErrorKind int

// The kinds there are.
const (
	// Mistaken is anything the statement got wrong.
	Mistaken SQLErrorKind = iota
	// NotAllowed is a change by somebody who may only read, or what the role has no right to.
	NotAllowed
	// TooLong is over the time limit.
	TooLong
	// TooLarge is a row that is larger than can be returned.
	TooLarge
)

// Table is a table or a view, for whoever writes SQL.
type Table struct {
	Schema        string        `json:"schema"`
	Name          string        `json:"name"`
	Kind          string        `json:"kind" enum:"table,view,materialized view,foreign table"`
	Comment       string        `json:"comment,omitempty"`
	EstimatedRows int64         `json:"estimatedRows,omitempty" doc:"As Postgres last counted. Left out when it has not."`
	Columns       []TableColumn `json:"columns" nullable:"false"`
	PrimaryKey    []string      `json:"primaryKey,omitempty"`
	ForeignKeys   []string      `json:"foreignKeys,omitempty" doc:"As in SQL." example:"FOREIGN KEY (customer_id) REFERENCES customers(id)"`
	Indexes       []string      `json:"indexes,omitempty" doc:"As in SQL."`
}

// TableColumn is a column of a table.
type TableColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type" example:"timestamp with time zone"`
	Nullable bool   `json:"nullable,omitempty"`
	Default  string `json:"default,omitempty"`
	Comment  string `json:"comment,omitempty"`
}
