package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/project"
)

// Requester is who asked for an operation.
type Requester struct {
	Kind  string `json:"kind" doc:"person, system for scheduled work, or administrator for a change made directly in Kubernetes."`
	ID    string `json:"id,omitempty"`
	Name  string `json:"name"`
	Agent string `json:"agent,omitempty" doc:"The agent that acted for the person, when one did."`
}

// OperationStep is one step of an operation.
type OperationStep struct {
	Name       string     `json:"name"`
	Phase      string     `json:"phase"`
	Message    string     `json:"message,omitempty"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// OperationSummary is an operation as the thing it changes shows it.
type OperationSummary struct {
	Name       string     `json:"name" doc:"To follow it at /projects/{project}/operations/{operation}."`
	Type       string     `json:"type" doc:"Such as create, update, resize, stop, start, delete or backup. Others can be added."`
	Phase      string     `json:"phase" doc:"Pending, Running, Succeeded or Failed. Others can be added; only Succeeded and Failed are an end."`
	Message    string     `json:"message,omitempty"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// Operation is one tracked action on a database.
type Operation struct {
	OperationSummary
	Project   string          `json:"project"`
	Database  string          `json:"database"`
	Requester Requester       `json:"requester"`
	Steps     []OperationStep `json:"steps" nullable:"false"`
}

// AuditEntry is one action of a person or an agent.
type AuditEntry struct {
	At        time.Time `json:"at"`
	Person    Owner     `json:"person"`
	Agent     string    `json:"agent,omitempty" doc:"The agent that acted for the person, when one did."`
	TokenID   string    `json:"tokenId,omitempty" doc:"The access token that was used, when one was."`
	Action    string    `json:"action" example:"delete-database" doc:"The operationId in this description."`
	Project   string    `json:"project,omitempty"`
	Database  string    `json:"database,omitempty"`
	Target    string    `json:"target,omitempty" doc:"What else it was about, such as the name of a backup."`
	Detail    string    `json:"detail,omitempty" doc:"What was asked for."`
	Operation string    `json:"operation,omitempty" doc:"The operation it started."`
	Outcome   string    `json:"outcome" doc:"done, refused or failed, or started while there is no answer yet."`
	Message   string    `json:"message,omitempty" doc:"Why it was refused or failed."`
}

// page is the body of an answer that may have more to it.
type page[T any] struct {
	Items []T    `json:"items" nullable:"false"`
	Next  string `json:"next,omitempty" doc:"Give this as before to read on. Left out at the end."`
}

// Paging asks for a part of a long list.
type Paging struct {
	Limit  int    `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Before string `query:"before" pattern:"^[0-9]{0,18}$" patternDescription:"the next of an earlier answer" doc:"The next of an earlier answer."`
}

func (p Paging) of(project, database string) history.Page {
	before, _ := strconv.ParseInt(p.Before, 10, 64) // The pattern lets nothing else in.
	return history.Page{Project: project, Database: database, Before: before, Limit: p.Limit}
}

func paged[T, R any](p Paging, records []R, seq func(R) int64, show func(R) T) page[T] {
	out := page[T]{Items: []T{}}
	for _, r := range records {
		out.Items = append(out.Items, show(r))
	}
	if len(records) == p.Limit {
		out.Next = strconv.FormatInt(seq(records[len(records)-1]), 10)
	}
	return out
}

func summaryOf(last *v1alpha1.LastOperation) *OperationSummary {
	if last == nil {
		return nil
	}
	return &OperationSummary{last.Name, string(last.Type), string(last.Phase), last.Message, timeOf(last.StartedAt), timeOf(last.FinishedAt)}
}

// pending is an operation that the controller has not recorded yet.
func pending(r operation.Request, name string) *OperationSummary {
	return &OperationSummary{Name: name, Type: string(r.Type), Phase: string(v1alpha1.OperationPending), Message: "It is about to start."}
}

// current is the operation that the state of a database comes from.
func current(db *v1alpha1.Database) *OperationSummary {
	name, last := operation.Change(db, db.Generation), db.Status.LastOperation
	if !db.DeletionTimestamp.IsZero() {
		name = operation.Name(db, operation.Delete)
	}
	if last != nil && last.Name == name {
		return summaryOf(last)
	}
	kind := v1alpha1.OperationUpdate
	switch {
	case !db.DeletionTimestamp.IsZero():
		kind = v1alpha1.OperationDelete
	case db.Generation == 1:
		kind = v1alpha1.OperationCreate
	}
	return pending(operation.RequestOf(db, name, kind == v1alpha1.OperationCreate, kind), name)
}

func operationOf(in, name, database string, kind v1alpha1.OperationType, by v1alpha1.Requester, phase v1alpha1.OperationPhase, message string, steps []v1alpha1.OperationStep, started, finished *time.Time) Operation {
	if phase == "" {
		phase = v1alpha1.OperationPending
	}
	out := Operation{OperationSummary{name, string(kind), string(phase), message, started, finished}, in, database, Requester{by.Kind, by.ID, by.Name, by.Agent}, []OperationStep{}}
	for _, s := range steps {
		out.Steps = append(out.Steps, OperationStep{s.Name, string(s.Phase), s.Message, timeOf(s.StartedAt), timeOf(s.FinishedAt)})
	}
	return out
}

func liveOperation(in string, o *v1alpha1.Operation) Operation {
	return operationOf(in, o.Name, o.Spec.Database, o.Spec.Type, o.Spec.Requester, o.Status.Phase, o.Status.Message, o.Status.Steps, timeOf(o.Status.StartedAt), timeOf(o.Status.FinishedAt))
}

func pastOperation(o history.Operation) Operation {
	utc := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		at := t.UTC()
		return &at
	}
	return operationOf(o.Project, o.Name, o.Database, o.Type, o.Requester, o.Phase, o.Message, o.Steps, utc(o.StartedAt), utc(o.Finish))
}

func entryOf(e history.Entry) AuditEntry {
	return AuditEntry{e.At.UTC(), Owner{e.PersonID, e.PersonName}, e.Agent, e.TokenID, e.Action, e.Project, e.Database, e.Target, e.Detail, e.Operation, e.Outcome, e.Message}
}

// narrow limits a question about a project to what the caller may see. A token for one
// database sees that one only.
func (s *server) narrow(ctx context.Context, in, database string) (string, error) {
	p, err := s.in(ctx, in, identity.View, nil)
	if err != nil {
		return "", err
	}
	who := caller(ctx)
	if database == "" && who.Limits != nil {
		database = who.Limits.Database
	}
	if !who.May(identity.View, identity.Target{Project: in, Groups: p.Spec.Groups, Database: database}) {
		return "", refuse(http.StatusNotFound, "project %q has no database %q", in, database)
	}
	return database, nil
}

func (s *server) noHistory(err error) error {
	s.log.Error("the history database cannot be used", "error", err)
	return refuse(http.StatusServiceUnavailable, "the history cannot be read right now; try again shortly")
}

func (s *server) operations(api huma.API) {
	add(api, s, "operations", "list-operations", http.MethodGet, "/projects/{project}/operations", "What was done to the databases of a project, deleted ones too, latest first", http.StatusOK,
		func(ctx context.Context, in *struct {
			InProject
			Paging
			Database string `query:"database" doc:"Only those of this database."`
		}) (*body[page[Operation]], error) {
			database, err := s.narrow(ctx, in.Project, in.Database)
			if err != nil {
				return nil, err
			}
			// Those in Kubernetes first: one that finishes in between is then seen twice, and not
			// missed.
			var live v1alpha1.OperationList
			if err := s.Client.List(ctx, &live, client.InNamespace(project.Namespace(in.Project))); err != nil {
				return nil, err
			}
			past, err := s.History.Operations(ctx, in.of(in.Project, database))
			if err != nil {
				return nil, s.noHistory(err)
			}
			out := paged(in.Paging, past, func(o history.Operation) int64 { return o.Seq }, pastOperation)
			if in.Before == "" {
				var running []Operation
				for i := range live.Items {
					o := &live.Items[i]
					if (database == "" || o.Spec.Database == database) && !slices.ContainsFunc(past, func(p history.Operation) bool { return p.Name == o.Name }) {
						running = append(running, liveOperation(in.Project, o))
					}
				}
				slices.SortStableFunc(running, func(a, b Operation) int {
					if a.StartedAt == nil || b.StartedAt == nil {
						return 0
					}
					return b.StartedAt.Compare(*a.StartedAt)
				})
				out.Items = append(running, out.Items...)
			}
			return &body[page[Operation]]{out}, nil
		})
	add(api, s, "operations", "get-operation", http.MethodGet, "/projects/{project}/operations/{operation}", "One operation, to follow it until it has succeeded or failed", http.StatusOK,
		func(ctx context.Context, in *struct {
			InProject
			Operation string `path:"operation" doc:"Name of the operation."`
		}) (*body[Operation], error) {
			if _, err := s.narrow(ctx, in.Project, ""); err != nil {
				return nil, err
			}
			missing := refuse(http.StatusNotFound, "project %q has no operation %q; one that was only just asked for appears within seconds", in.Project, in.Operation)
			visible := func(o Operation) (*body[Operation], error) {
				if _, err := s.narrow(ctx, in.Project, o.Database); err != nil {
					return nil, missing
				}
				if operation.Finished(v1alpha1.OperationPhase(o.Phase)) {
					s.settled(ctx, in.Project, o)
				}
				return &body[Operation]{o}, nil
			}
			var live v1alpha1.Operation
			err := s.Client.Get(ctx, client.ObjectKey{Namespace: project.Namespace(in.Project), Name: in.Operation}, &live)
			if err == nil {
				return visible(liveOperation(in.Project, &live))
			}
			if !apierrors.IsNotFound(err) {
				return nil, err
			}
			past, err := s.History.Operation(ctx, in.Project, in.Operation)
			if errors.Is(err, history.ErrNone) {
				return nil, missing
			}
			if err != nil {
				return nil, s.noHistory(err)
			}
			return visible(pastOperation(past))
		})
	add(api, s, "operations", "list-project-audit", http.MethodGet, "/projects/{project}/audit", "Who did what in a project, refused attempts too, latest first", http.StatusOK,
		func(ctx context.Context, in *struct {
			InProject
			Paging
			Database string `query:"database" doc:"Only what was about this database."`
		}) (*body[page[AuditEntry]], error) {
			database, err := s.narrow(ctx, in.Project, in.Database)
			if err != nil {
				return nil, err
			}
			return s.audit(ctx, in.Paging, in.Project, database)
		})
	add(api, s, "operations", "list-audit", http.MethodGet, "/audit", "Who did what in the whole installation, as a platform administrator, latest first", http.StatusOK,
		func(ctx context.Context, in *struct{ Paging }) (*body[page[AuditEntry]], error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			return s.audit(ctx, in.Paging, "", "")
		})
}

func (s *server) audit(ctx context.Context, p Paging, in, database string) (*body[page[AuditEntry]], error) {
	entries, err := s.History.Audit(ctx, p.of(in, database))
	if err != nil {
		return nil, s.noHistory(err)
	}
	return &body[page[AuditEntry]]{paged(p, entries, func(e history.Entry) int64 { return e.Seq }, entryOf)}, nil
}

// settled waits until the database knows of the end of its operation too, which the controller
// writes a moment later. Who hears that one is over can then make the next change.
func (s *server) settled(ctx context.Context, inProject string, o Operation) {
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
		var db v1alpha1.Database
		if err := s.Client.Get(ctx, client.ObjectKey{Namespace: project.Namespace(inProject), Name: o.Database}, &db); err != nil ||
			!db.DeletionTimestamp.IsZero() || operation.Change(&db, db.Generation) != o.Name || operation.Busy(&db, time.Now()) == "" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}
