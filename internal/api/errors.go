package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/internal/invalid"
)

// Error is the body of every refusal.
type Error struct {
	status int
	Detail ErrorDetail `json:"error"`
}

// ErrorDetail says what was wrong and what would be accepted.
type ErrorDetail struct {
	Code     string       `json:"code" enum:"invalid,unauthenticated,forbidden,not_found,conflict,busy,identity_unavailable,unavailable,internal" doc:"The kind of refusal, for programs."`
	Message  string       `json:"message" doc:"What was wrong and what would be accepted, for people."`
	Fields   []FieldError `json:"fields,omitempty" doc:"The fields at fault, when it is about any."`
	Position int          `json:"position,omitempty" doc:"Where in a statement of SQL, in characters from 1."`
}

// FieldError is what is wrong with one field.
type FieldError struct {
	Field   string `json:"field" doc:"Path of the field in the request, such as postgres.version."`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Detail.Message }

// GetStatus is the HTTP status.
func (e *Error) GetStatus() int { return e.status }

var codes = map[int]string{
	http.StatusUnauthorized: "unauthenticated", http.StatusForbidden: "forbidden", http.StatusNotFound: "not_found",
	http.StatusConflict: "conflict", http.StatusServiceUnavailable: "unavailable", http.StatusInternalServerError: "internal",
}

func refuse(status int, format string, args ...any) *Error {
	code, ok := codes[status]
	if !ok {
		code = "invalid"
	}
	return &Error{status, ErrorDetail{Code: code, Message: fmt.Sprintf(format, args...)}}
}

func badField(field, format string, args ...any) *Error {
	e := refuse(http.StatusUnprocessableEntity, format, args...)
	e.Detail.Fields = []FieldError{{field, e.Detail.Message}}
	return e
}

// The library makes its refusals of malformed requests through this variable. Its own shape
// repeats the value that was sent, which can be a key.
func init() {
	huma.NewError = func(status int, message string, causes ...error) huma.StatusError {
		e := refuse(status, "%s", message)
		var said []string
		for _, cause := range causes {
			detail := new(huma.ErrorDetail)
			if !errors.As(cause, &detail) {
				if status < http.StatusInternalServerError && cause != nil {
					said = append(said, "the body is not valid JSON")
				}
				continue
			}
			field, message := strings.TrimPrefix(strings.TrimPrefix(detail.Location, "body"), "."), detail.Message
			if missing := missingProperty.FindStringSubmatch(message); missing != nil {
				field, message = strings.TrimPrefix(field+"."+missing[1], "."), "it is needed"
			}
			if status == http.StatusBadRequest && field == "" {
				message = "the body is not valid JSON"
			}
			if field != "" {
				e.Detail.Fields = append(e.Detail.Fields, FieldError{field, message})
			}
			said = append(said, strings.TrimPrefix(field+": "+message, ": "))
		}
		if len(said) > 0 {
			e.Detail.Message = strings.Join(said, "; ")
		}
		return e
	}
}

var (
	missingProperty = regexp.MustCompile(`^expected required property (\S+) to be present$`)
	deniedBy        = regexp.MustCompile(`^admission webhook "[^"]*" denied the request: `)
	// Kubernetes repeats the value in front of the message a rule has.
	invalidValue = regexp.MustCompile(`^Invalid value: ("(?:[^"\\]|\\.)*"|[^:]*): `)
)

// translate makes a refusal by Kubernetes or the admission check one of the API's. The words
// of the admission check stay as they are.
func (s *server) translate(err error) error {
	if own := new(Error); errors.As(err, &own) {
		return own
	}
	if e := new(invalid.Error); errors.As(err, &e) {
		return badField(fieldName(e.Field), "%s", e.Message)
	}
	kube := *new(apierrors.APIStatus)
	if !errors.As(err, &kube) {
		return s.internal(err)
	}
	status := kube.Status()
	message := deniedBy.ReplaceAllString(status.Message, "")
	switch {
	case apierrors.IsNotFound(err):
		return refuse(http.StatusNotFound, "it does not exist, or no longer")
	case apierrors.IsAlreadyExists(err):
		return refuse(http.StatusConflict, "there is already one of that name; choose another name")
	case apierrors.IsConflict(err) && message != status.Message:
		e := refuse(http.StatusConflict, "%s", message)
		e.Detail.Code = "busy"
		return e
	case apierrors.IsConflict(err):
		return refuse(http.StatusConflict, "somebody else changed it at the same moment; read it again and repeat the change")
	case message != status.Message:
		e := refuse(http.StatusUnprocessableEntity, "%s", message)
		e.Detail.Fields = causes(status.Details)
		return e
	case apierrors.IsInvalid(err):
		e := refuse(http.StatusUnprocessableEntity, "%s", message)
		e.Detail.Fields = causes(status.Details)
		if status.Details != nil && len(status.Details.Causes) > 0 {
			var said []string
			for _, cause := range status.Details.Causes {
				said = append(said, strings.TrimPrefix(fieldName(cause.Field)+": "+invalidValue.ReplaceAllString(cause.Message, ""), ": "))
			}
			e.Detail.Message = strings.Join(said, "; ")
		}
		return e
	case strings.Contains(message, "exceeded quota"):
		// Two requests came at once, and Kubernetes' own count caught the second.
		return refuse(http.StatusUnprocessableEntity, "the project has no quota left for this; read the project to see what is used")
	}
	return s.internal(err)
}

func causes(details *metav1.StatusDetails) []FieldError {
	if details == nil {
		return nil
	}
	var fields []FieldError
	for _, cause := range details.Causes {
		if field := fieldName(cause.Field); field != "" {
			fields = append(fields, FieldError{field, invalidValue.ReplaceAllString(cause.Message, "")})
		}
	}
	return fields
}

// fieldName turns the path in a resource into the one in the API.
func fieldName(path string) string {
	switch path {
	case "metadata.name":
		return "name"
	case "metadata.namespace":
		return "project"
	case "spec", "<nil>":
		return ""
	}
	// Of a restore, what it is made from and what is made are one body in the API.
	path = strings.TrimPrefix(path, "spec.")
	return strings.TrimPrefix(strings.TrimPrefix(path, "source."), "target.")
}

// internal hides what went wrong from the caller, and logs it.
func (s *server) internal(err error) error {
	s.log.Error("a request failed", "error", err)
	return refuse(http.StatusInternalServerError, "something went wrong in Isotope; it was logged, and trying again may help")
}

func writeError(w http.ResponseWriter, e *Error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.status)
	_ = json.NewEncoder(w).Encode(e)
}
