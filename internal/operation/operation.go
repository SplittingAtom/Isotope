// Package operation is what the API server, the admission check and the controller agree on
// about operations: how a change says who asked for it, what the operation is called, and
// when another may start.
//
// Every change of a database's spec is one operation, which the controller records. Its name
// comes from the change, so that whoever made the change knows it at once. The person is
// written on the resource in the same request as the change, so neither is there without the
// other.
//
// One runs at a time (R-OPS-2):
//
//   - A change, a stop or a start is refused while a change or a named backup is running.
//   - A named backup waits until the change is finished.
//   - A delete is always accepted, and ends what is running.
//
// A database that has failed, or whose change takes longer than Stalled, can be changed again,
// because a change may be what puts it right. One that is being upgraded to another major version
// cannot.
package operation

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

const (
	// Annotation holds the last Request on a database or backup.
	Annotation = "isotope.splittingatom.io/request"
	// LabelDatabase is the database an operation is about.
	LabelDatabase = "isotope.splittingatom.io/database"
	// Stalled is how long a change keeps others out.
	Stalled = 30 * time.Minute
)

// The names of what is not a change of the spec.
const (
	Delete = "delete"
	Backup = "backup"
	// SuperuserEnd is when a superuser credential ends, and Superuser when it begins to work.
	Superuser    = "superuser"
	SuperuserEnd = "superuser-end"
)

// Request says who asked for a change.
type Request struct {
	// Operation is the name of the one it is for. A later change that says nothing about who
	// made it must not be put down to this person.
	Operation string                 `json:"operation"`
	Type      v1alpha1.OperationType `json:"type"`
	Requester v1alpha1.Requester     `json:"requester"`
}

// Name of the operation that does something to an object.
func Name(object metav1.Object, what string) string {
	uid := string(object.GetUID())
	return fmt.Sprintf("%s-%s-%s", object.GetName(), uid[:min(8, len(uid))], what)
}

// Change names the operation that makes a generation of a database's spec.
func Change(db *v1alpha1.Database, generation int64) string {
	return Name(db, strconv.FormatInt(generation, 10))
}

// Stamp writes a request on the object it changes.
func Stamp(object metav1.Object, request Request) {
	text, _ := json.Marshal(request) // Strings only, so it cannot fail.
	annotations := maps.Clone(object.GetAnnotations())
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[Annotation] = string(text)
	object.SetAnnotations(annotations)
}

// StampNew is Stamp for an object that is about to be created and has no name of an operation
// yet. It counts for the first one.
func StampNew(object metav1.Object, kind v1alpha1.OperationType, by v1alpha1.Requester) {
	Stamp(object, Request{Type: kind, Requester: by})
}

// RequestOf returns who asked for an operation. Without a word about it, somebody changed the
// resource in Kubernetes directly.
func RequestOf(object metav1.Object, name string, first bool, kind v1alpha1.OperationType) Request {
	var r Request
	err := json.Unmarshal([]byte(object.GetAnnotations()[Annotation]), &r)
	if err == nil && r.Requester.Name != "" && r.Type != "" && (r.Operation == name || first && r.Operation == "") {
		return r
	}
	return Request{Operation: name, Type: kind, Requester: v1alpha1.Requester{Kind: "administrator", Name: "Kubernetes administrator"}}
}

// TypeOf names the kind of change between two specs, or nothing when they are the same.
func TypeOf(before, after *v1alpha1.DatabaseSpec) v1alpha1.OperationType {
	switch {
	case equality.Semantic.DeepEqual(before, after):
		return ""
	case before.State != after.State && after.State == v1alpha1.StateStopped:
		return v1alpha1.OperationStop
	case before.State != after.State:
		return v1alpha1.OperationStart
	case before.Postgres != nil && after.Postgres != nil && before.Postgres.Version != after.Postgres.Version:
		return v1alpha1.OperationMajorUpgrade
	case before.Postgres != nil && after.Postgres != nil && before.Postgres.Release != after.Postgres.Release:
		return v1alpha1.OperationMinorUpgrade
	case before.Preset != after.Preset || before.Shape != after.Shape || before.ReadReplicas != after.ReadReplicas || before.Storage.Cmp(after.Storage) != 0:
		return v1alpha1.OperationResize
	}
	return v1alpha1.OperationUpdate
}

// Finished says whether a phase is an end. One that is not known here, such as held, is not.
func Finished(phase v1alpha1.OperationPhase) bool {
	return phase == v1alpha1.OperationSucceeded || phase == v1alpha1.OperationFailed
}

// Between says whether a database does not run the major version yet that its spec asks for.
func Between(db *v1alpha1.Database) bool {
	major, _, _ := strings.Cut(db.Status.Version, ".")
	return db.Spec.Postgres != nil && major != "" && major != db.Spec.Postgres.Version
}

// Busy says why a database cannot be changed now, or nothing when it can.
func Busy(db *v1alpha1.Database, now time.Time) string {
	last := db.Status.LastOperation
	switch {
	case !db.DeletionTimestamp.IsZero():
		return fmt.Sprintf("the database %q is being deleted", db.Name)
	case last == nil || last.Name != Change(db, db.Generation):
		return fmt.Sprintf("the database %q was changed a moment ago, and only one operation runs at a time; try again when that one has finished", db.Name)
	case Finished(last.Phase):
		return ""
	case Between(db):
		// Its files are of one version and its spec asks for another. It gets there or back by itself.
		return fmt.Sprintf("the database %q is being upgraded to Postgres %s, and only one operation runs at a time; try again when that has finished", db.Name, db.Spec.Postgres.Version)
	case db.Status.Phase == v1alpha1.PhaseFailed:
		return ""
	case last.StartedAt != nil && now.Sub(last.StartedAt.Time) > Stalled:
		return ""
	}
	return fmt.Sprintf("the operation %q of the database %q is still running, and only one runs at a time; try again when it has finished", last.Type, db.Name)
}
