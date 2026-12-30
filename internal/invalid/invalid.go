// Package invalid is a refusal of something a person asked for, with the field it is about.
package invalid

import (
	"errors"
	"fmt"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Error says what is wrong and what would be accepted.
type Error struct {
	// Field as a path in the resource, such as "spec.storage".
	Field, Message string
}

func (e *Error) Error() string { return e.Message }

// At refuses the value of a field.
func At(field, format string, args ...any) error {
	return &Error{field, fmt.Sprintf(format, args...)}
}

// Busy is a refusal of something that would be right a little later.
type Busy struct{ Message string }

func (e *Busy) Error() string { return e.Message }

// Status passes through Kubernetes.
func (e *Busy) Status() metav1.Status {
	return metav1.Status{Status: metav1.StatusFailure, Code: http.StatusConflict, Reason: metav1.StatusReasonConflict, Message: e.Message}
}

// refusal carries the field through Kubernetes, which passes on only errors of its own kind.
type refusal struct{ error }

func (r refusal) Unwrap() error { return r.error }

func (r refusal) Status() metav1.Status {
	status := metav1.Status{Status: metav1.StatusFailure, Code: http.StatusUnprocessableEntity, Reason: metav1.StatusReasonInvalid, Message: r.Error()}
	if e := new(Error); errors.As(r.error, &e) {
		status.Details = &metav1.StatusDetails{Causes: []metav1.StatusCause{{Type: metav1.CauseTypeFieldValueInvalid, Field: e.Field, Message: e.Message}}}
	}
	return status
}

// ToKubernetes makes a refusal one that the admission check can answer with. Another error
// stays as it is.
func ToKubernetes(err error) error {
	if e := new(Error); errors.As(err, &e) {
		return refusal{err}
	}
	return err
}
