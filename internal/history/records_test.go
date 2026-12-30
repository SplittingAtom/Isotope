package history_test

import (
	"errors"
	"testing"
	"time"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/pgtest"
)

func TestRecords(t *testing.T) {
	ctx := t.Context()
	store, err := history.Open(ctx, pgtest.Start(t))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now()
	for _, o := range []struct {
		name, project, database string
		age                     time.Duration
	}{{"old", "shop", "notes", 366 * 24 * time.Hour}, {"first", "shop", "notes", 48 * time.Hour}, {"other", "shop", "carts", time.Hour}, {"away", "lab", "notes", time.Hour}, {"last", "shop", "notes", time.Minute}} {
		at := now.Add(-o.age)
		record := history.Operation{Name: o.name, Project: o.project, Database: o.database, Type: v1alpha1.OperationResize, Requester: v1alpha1.Requester{Kind: "person", ID: "ada", Name: "Ada", Agent: "helper"},
			Phase: v1alpha1.OperationSucceeded, Steps: []v1alpha1.OperationStep{{Name: "Switchover", Phase: v1alpha1.OperationSucceeded}}, StartedAt: &at, Finish: &at}
		for range 2 { // The controller may save one again.
			if err := store.SaveOperation(ctx, record); err != nil {
				t.Fatal(err)
			}
		}
	}
	names := func(p history.Page) (names string, last int64) {
		t.Helper()
		found, err := store.Operations(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range found {
			names, last = names+o.Name+" ", o.Seq
		}
		return names, last
	}
	got, last := names(history.Page{Project: "shop", Database: "notes", Limit: 2})
	if got != "last first " {
		t.Errorf("got %q", got)
	}
	if got, _ := names(history.Page{Project: "shop", Database: "notes", Limit: 2, Before: last}); got != "old " {
		t.Errorf("the next page: %q", got)
	}
	o, err := store.Operation(ctx, "shop", "last")
	if err != nil || o.Requester.Agent != "helper" || len(o.Steps) != 1 || o.Steps[0].Name != "Switchover" || o.StartedAt == nil {
		t.Errorf("got %+v, %v", o, err)
	}
	if _, err := store.Operation(ctx, "lab", "last"); !errors.Is(err, history.ErrNone) {
		t.Errorf("an operation of another project: %v", err)
	}

	seq, err := store.Begin(ctx, history.Entry{PersonID: "ada", PersonName: "Ada", Action: "delete-database", Project: "shop", Database: "notes"})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := store.Audit(ctx, history.Page{Project: "shop", Limit: 10})
	if err != nil || len(entries) != 1 || entries[0].Outcome != "started" {
		t.Fatalf("got %+v, %v", entries, err)
	}
	if err := store.End(ctx, history.Entry{Seq: seq, Project: "shop", Database: "notes", Outcome: "done", Operation: "last"}); err != nil {
		t.Fatal(err)
	}

	// Each kind has a period of its own, whatever became of the database.
	if err := store.Prune(ctx, now.Add(-time.Hour), now.AddDate(0, 0, -365)); err != nil {
		t.Fatal(err)
	}
	if got, _ := names(history.Page{Project: "shop", Limit: 10}); got != "last other first " {
		t.Errorf("after a year: %q", got)
	}
	if entries, err := store.Audit(ctx, history.Page{Limit: 10}); err != nil || len(entries) != 1 || entries[0].Outcome != "done" || entries[0].PersonName != "Ada" {
		t.Errorf("got %+v, %v", entries, err)
	}
	if err := store.Prune(ctx, now.Add(time.Hour), now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := names(history.Page{Limit: 10}); got != "last away other " {
		t.Errorf("after a day: %q", got)
	}
	if entries, err := store.Audit(ctx, history.Page{Limit: 10}); err != nil || len(entries) != 0 {
		t.Errorf("got %+v, %v", entries, err)
	}
}
