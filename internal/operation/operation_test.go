package operation_test

import (
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/operation"
)

func TestBusy(t *testing.T) {
	now := time.Now()
	db := func(change func(*v1alpha1.Database)) *v1alpha1.Database {
		db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Name: "notes", UID: "0123456789", Generation: 3}}
		started := metav1.NewTime(now.Add(-time.Minute))
		db.Status.LastOperation = &v1alpha1.LastOperation{Name: "notes-01234567-3", Type: v1alpha1.OperationResize, Phase: v1alpha1.OperationRunning, StartedAt: &started}
		change(db)
		return db
	}
	for name, test := range map[string]struct {
		change func(*v1alpha1.Database)
		want   string
	}{
		"running":                     {func(*v1alpha1.Database) {}, `the operation "resize" of the database "notes" is still running`},
		"a phase of a later version":  {func(db *v1alpha1.Database) { db.Status.LastOperation.Phase = "Held" }, "is still running"},
		"changed and not begun":       {func(db *v1alpha1.Database) { db.Generation = 4 }, "was changed a moment ago"},
		"not begun after a failure":   {func(db *v1alpha1.Database) { db.Generation, db.Status.Phase = 4, v1alpha1.PhaseFailed }, "was changed a moment ago"},
		"nothing is known":            {func(db *v1alpha1.Database) { db.Status.LastOperation = nil }, "was changed a moment ago"},
		"succeeded":                   {func(db *v1alpha1.Database) { db.Status.LastOperation.Phase = v1alpha1.OperationSucceeded }, ""},
		"failed":                      {func(db *v1alpha1.Database) { db.Status.LastOperation.Phase = v1alpha1.OperationFailed }, ""},
		"the database failed already": {func(db *v1alpha1.Database) { db.Status.Phase = v1alpha1.PhaseFailed }, ""},
		"stalled": {func(db *v1alpha1.Database) {
			long := metav1.NewTime(now.Add(-operation.Stalled - time.Second))
			db.Status.LastOperation.StartedAt = &long
		}, ""},
		"being deleted": {func(db *v1alpha1.Database) { at := metav1.NewTime(now); db.DeletionTimestamp = &at }, "is being deleted"},
	} {
		if got := operation.Busy(db(test.change), now); test.want == "" && got != "" || !strings.Contains(got, test.want) {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
}

func TestTypeOf(t *testing.T) {
	spec := func(change func(*v1alpha1.DatabaseSpec)) *v1alpha1.DatabaseSpec {
		s := &v1alpha1.DatabaseSpec{State: v1alpha1.StateRunning, Preset: "small", Storage: resource.MustParse("1Gi")}
		change(s)
		return s
	}
	before := spec(func(*v1alpha1.DatabaseSpec) {})
	older, newer := spec(func(s *v1alpha1.DatabaseSpec) { s.Postgres = &v1alpha1.PostgresSpec{Version: "18"} }), spec(func(s *v1alpha1.DatabaseSpec) { s.Postgres = &v1alpha1.PostgresSpec{Version: "19"} })
	if got := operation.TypeOf(older, newer); got != v1alpha1.OperationMajorUpgrade {
		t.Errorf("another major version is %q", got)
	}
	for want, change := range map[v1alpha1.OperationType]func(*v1alpha1.DatabaseSpec){
		"":                       func(s *v1alpha1.DatabaseSpec) { s.Storage = resource.MustParse("1024Mi") },
		v1alpha1.OperationStop:   func(s *v1alpha1.DatabaseSpec) { s.State, s.Preset = v1alpha1.StateStopped, "large" },
		v1alpha1.OperationResize: func(s *v1alpha1.DatabaseSpec) { s.ReadReplicas = 1 },
		v1alpha1.OperationUpdate: func(s *v1alpha1.DatabaseSpec) { s.Backup.RetentionDays = 9 },
	} {
		if got := operation.TypeOf(before, spec(change)); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := operation.TypeOf(spec(func(s *v1alpha1.DatabaseSpec) { s.State = v1alpha1.StateStopped }), before); got != v1alpha1.OperationStart {
		t.Errorf("got %q, want start", got)
	}
}

// A person is not named for a change that somebody else made after theirs.
func TestRequestOf(t *testing.T) {
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Name: "notes", UID: "0123456789"}}
	ada := v1alpha1.Requester{Kind: "person", ID: "ada", Name: "Ada"}
	operation.Stamp(db, operation.Request{Operation: operation.Change(db, 2), Type: v1alpha1.OperationStop, Requester: ada})
	if r := operation.RequestOf(db, operation.Change(db, 2), false, v1alpha1.OperationUpdate); r.Requester != ada || r.Type != v1alpha1.OperationStop {
		t.Errorf("got %+v", r)
	}
	if r := operation.RequestOf(db, operation.Change(db, 3), false, v1alpha1.OperationUpdate); r.Requester.Kind != "administrator" || r.Type != v1alpha1.OperationUpdate {
		t.Errorf("got %+v", r)
	}
	operation.StampNew(db, v1alpha1.OperationCreate, ada)
	if r := operation.RequestOf(db, operation.Change(db, 2), false, v1alpha1.OperationUpdate); r.Requester.Kind != "administrator" {
		t.Errorf("the request to create it counts for a later change: %+v", r)
	}
}
