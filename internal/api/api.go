// Package api is the REST API: the only writer of Isotope's resources for people and agents.
// The console, the CLI and the MCP server use nothing else. It checks the caller's role, and
// leaves whether the request itself is right to the admission check, which everybody passes.
//
// The OpenAPI description in docs/api is made from the types here. Run make generate after
// changing one.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/objectstore"
	"github.com/splittingatom/isotope/internal/project"
	"github.com/splittingatom/isotope/internal/prometheus"
	"github.com/splittingatom/isotope/internal/signin"
	"github.com/splittingatom/isotope/internal/version"
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=projects;databases;backups;restores;upgradechecks;objectstores;computepresets;postgrescatalogs;parameterpolicies;platformsettings;credentials,verbs=get;list;create;update;patch;delete
// To admit a namespace is to set a label on it.
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=objectstores/finalizers,verbs=update
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=operations;deleteddatabases,verbs=get;list
// +kubebuilder:rbac:groups="",resources=secrets,namespace=isotope-system,verbs=get;create;update

const (
	// Base is where version 1 is served.
	Base = "/api/v1"
	// DescriptionPath is the OpenAPI description, open to everybody.
	DescriptionPath = Base + "/openapi.json"

	// AnnotationCreatedBy is the id of the person who created a database, who may manage it as a
	// member.
	AnnotationCreatedBy = v1alpha1.AnnotationCreatedBy
	// AnnotationCreatedByName is that person's name at the time, for showing.
	AnnotationCreatedByName = v1alpha1.AnnotationCreatedByName
)

// Options are what the server needs. All are required, but OpenStore and SignIn.
type Options struct {
	// Client reads and writes without a cache, so that what was just changed is seen.
	Client client.Client
	// Engines say what a change does to a database.
	Engines engine.Set
	// Namespace of the control plane.
	Namespace     string
	Authenticator *identity.Authenticator
	Tokens        identity.TokenStore
	// SignIn is for people with the console. Without it, every caller needs a credential.
	SignIn *signin.Service
	// History has the audit entries and finished operations.
	History   *history.Store
	OpenStore objectstore.Opener
	// ExternalAccess is whether databases can be opened to addresses outside the cluster.
	ExternalAccess bool
	// Prometheus is the cluster's, or nil when Isotope was not told of one.
	Prometheus *prometheus.Client
	// LogAudit writes each audit entry to the log too.
	LogAudit bool
	Log      *slog.Logger
}

type server struct {
	Options
	log   *slog.Logger
	taken taken
}

// Scheme has the kinds the API writes.
func Scheme() (*runtime.Scheme, error) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			return nil, err
		}
	}
	return scheme, nil
}

// Register serves the API on mux.
func Register(mux *http.ServeMux, options Options) {
	if options.OpenStore == nil {
		options.OpenStore = objectstore.Open
	}
	inner := http.NewServeMux()
	describe(inner, options)
	inner.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, refuse(http.StatusNotFound, "there is no %s %s; the description of the API is at %s", r.Method, r.URL.Path, DescriptionPath))
	})
	headers := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			next.ServeHTTP(w, r)
		})
	}
	guarded := options.Authenticator.Require(options.Log, inner)
	if options.SignIn != nil {
		guarded = options.SignIn.Wrap(guarded)
		mux.Handle(signin.Base, headers(options.SignIn.Handler()))
	}
	mux.Handle(Base+"/", headers(guarded))
	mux.Handle("GET "+DescriptionPath, headers(inner))
}

// Description is the OpenAPI description, as the server gives it.
func Description() ([]byte, error) {
	return describe(http.NewServeMux(), Options{Log: slog.Default()}).OpenAPI().YAML()
}

func describe(mux *http.ServeMux, options Options) huma.API {
	config := huma.DefaultConfig("Isotope", "v1")
	config.Info.Description = "Postgres databases in this cluster: create them, change them, back them up and give access to them."
	config.OpenAPIPath, config.DocsPath, config.SchemasPath = Base+"/openapi", "", ""
	config.CreateHooks = nil // It would add a link to a schema to every answer.
	config.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"credential": {Type: "http", Scheme: "bearer", Description: "A Catalyst sign-in, a Catalyst personal API key or an Isotope access token."},
	}
	config.Security = []map[string][]string{{"credential": {}}}
	api := humago.New(mux, config)
	s := &server{Options: options, log: options.Log.With("version", version.Version), taken: taken{now: map[string]int{}}}
	s.people(api)
	s.projects(api)
	s.databases(api)
	s.insight(api)
	s.sql(api)
	s.credentials(api)
	s.backups(api)
	s.restores(api)
	s.majorUpgrades(api)
	s.operations(api)
	s.platform(api)
	s.settings(api)
	s.usage(api)
	return api
}

// add registers one operation. tag groups it in the description.
func add[I, O any](api huma.API, s *server, tag, id, method, path, summary string, status int, handler func(context.Context, *I) (*O, error)) {
	var middlewares huma.Middlewares
	if method != http.MethodGet && id != previewChange && id != runSQL {
		middlewares = huma.Middlewares{s.audited(api, id)}
	}
	huma.Register(api, huma.Operation{Middlewares: middlewares, OperationID: id, Method: method, Path: Base + path, Summary: summary, Tags: []string{tag}, DefaultStatus: status,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusServiceUnavailable}},
		func(ctx context.Context, input *I) (*O, error) {
			out, err := handler(ctx, input)
			if err != nil {
				err = s.translate(err)
				note(ctx, func(e *history.Entry) { e.Message = err.Error() })
				return nil, err
			}
			return out, nil
		})
}

// body is an answer with a body.
type body[T any] struct{ Body T }

// list is the body of an answer with several things.
type list[T any] struct {
	Items []T `json:"items" nullable:"false"`
}

func listed[T any](items []T) *body[list[T]] {
	if items == nil {
		items = []T{}
	}
	return &body[list[T]]{list[T]{items}}
}

type nothing struct{}

func caller(ctx context.Context) identity.Principal {
	p, _ := identity.From(ctx) // Without one it may do nothing.
	return p
}

// in returns a project in which the caller may do something. db is the database it is about, or
// nil. To somebody without a role, a project looks like one that does not exist.
func (s *server) in(ctx context.Context, name string, action identity.Action, db *v1alpha1.Database) (*v1alpha1.Project, error) {
	var p v1alpha1.Project
	who, missing := caller(ctx), refuse(http.StatusNotFound, "there is no project %q, or you have no role in it", name)
	if err := s.Client.Get(ctx, client.ObjectKey{Name: name}, &p); client.IgnoreNotFound(err) != nil {
		return nil, err
	} else if err != nil {
		return nil, missing
	}
	target := identity.Target{Project: name, Groups: p.Spec.Groups}
	if db != nil {
		target.Database, target.CreatedBy = db.Name, db.Annotations[AnnotationCreatedBy]
	}
	if !who.May(identity.View, target) {
		// A token for one database may still name its project.
		if db != nil || who.Limits == nil || who.Limits.Project != name || who.RoleIn(p.Spec.Groups) < identity.RoleViewer {
			return nil, missing
		}
	}
	if action != identity.View && !who.May(action, target) {
		return nil, s.forbidden(who, p.Spec.Groups, action)
	}
	return &p, nil
}

func (s *server) forbidden(who identity.Principal, groups v1alpha1.GroupBindings, action identity.Action) *Error {
	if who.ReadOnly || who.Limits != nil && who.Limits.ReadOnly {
		return refuse(http.StatusForbidden, "this sign-in or access token can only read; use one that can also write")
	}
	needs := map[identity.Action]string{
		identity.CreateDatabase: "creating a database needs the role member or owner in the project",
		identity.RunSQL:         "running SQL needs the role member or owner in the project",
		identity.ManageDatabase: "changing a database needs the role owner in the project, or member for a database you created yourself",
		identity.ManageProject:  "this needs the role owner in the project",
		identity.Administer:     "only a platform administrator can do this",
	}[action]
	if who.Limits != nil && who.RoleIn(groups) > identity.RoleViewer {
		return refuse(http.StatusForbidden, "%s, and an access token that is not limited to less", needs)
	}
	return refuse(http.StatusForbidden, "%s; your role is %s", needs, who.RoleIn(groups))
}

func (s *server) administer(ctx context.Context) error {
	if who := caller(ctx); !who.May(identity.Administer, identity.Target{}) {
		return s.forbidden(who, v1alpha1.GroupBindings{}, identity.Administer)
	}
	return nil
}

// database returns a database on which the caller may do something, and its project.
func (s *server) database(ctx context.Context, in, name string, action identity.Action) (*v1alpha1.Database, error) {
	if _, err := s.in(ctx, in, identity.View, nil); err != nil {
		return nil, err
	}
	var db v1alpha1.Database
	missing := refuse(http.StatusNotFound, "project %q has no database %q", in, name)
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: project.Namespace(in), Name: name}, &db); client.IgnoreNotFound(err) != nil {
		return nil, err
	} else if err != nil {
		return nil, missing
	}
	if _, err := s.in(ctx, in, action, &db); err != nil {
		if e := new(Error); errors.As(err, &e) && e.status == http.StatusNotFound {
			return nil, missing
		}
		return nil, err
	}
	return &db, nil
}

// Status is the state of a thing.
type Status struct {
	Phase   string `json:"phase" doc:"The state in one word: Pending, Ready, Changing, Stopped, Failed or Deleting. Others can be added."`
	Reason  string `json:"reason,omitempty" doc:"Why, in one word."`
	Message string `json:"message,omitempty" doc:"Why, for people."`
}

func statusOf(object client.Object, s v1alpha1.Status) Status {
	out := Status{Phase: string(s.Phase)}
	if out.Phase == "" {
		out.Phase = string(v1alpha1.PhasePending)
	}
	for _, c := range s.Conditions {
		if c.Type == v1alpha1.ConditionReady {
			out.Reason, out.Message = c.Reason, c.Message
		}
	}
	if s.ObservedGeneration != 0 && s.ObservedGeneration != object.GetGeneration() {
		// The controller has not seen the last change yet.
		out = Status{Phase: string(v1alpha1.PhaseChanging), Reason: "Accepted", Message: "The change was accepted and is about to start."}
	}
	if object.GetDeletionTimestamp() != nil {
		out.Phase = string(v1alpha1.PhaseDeleting)
	}
	return out
}

func timeOf(t *metav1.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	at := t.UTC()
	return &at
}
