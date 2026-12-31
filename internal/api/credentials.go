package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/project"
)

const (
	// personalTakes is how long to wait for a person's credential to work.
	personalTakes = 30 * time.Second
	personalLook  = 250 * time.Millisecond
)

// Application is where the Secret for an application goes.
type Application struct {
	Namespace  string `json:"namespace" minLength:"1" maxLength:"63" doc:"One of the namespaces that accept credentials."`
	SecretName string `json:"secretName,omitempty" maxLength:"253" pattern:"^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$" patternDescription:"lowercase letters, digits, dashes and dots" doc:"Left out, it is the credential's name."`
}

// Credential is a role in a database for one consumer. It never has the password.
type Credential struct {
	Project     string       `json:"project"`
	Database    string       `json:"database"`
	Name        string       `json:"name"`
	Access      string       `json:"access" enum:"read-only,read-write,owner,superuser"`
	Role        string       `json:"role,omitempty" doc:"What it is called in the database, and so in its logs."`
	Application *Application `json:"application,omitempty" doc:"The Secret an application reads it from."`
	Person      *Owner       `json:"person,omitempty" doc:"Whom it was shown to."`
	ExpiresAt   *time.Time   `json:"expiresAt,omitempty" doc:"When a person's credential ends."`
	CreatedBy   *Owner       `json:"createdBy,omitempty"`
	CreatedAt   time.Time    `json:"createdAt"`
	Status      Status       `json:"status"`
}

// NewCredential asks for one for an application.
type NewCredential struct {
	Name        string      `json:"name" minLength:"1" maxLength:"58" pattern:"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" patternDescription:"lowercase letters, digits and dashes" example:"orders-app"`
	Access      string      `json:"access" enum:"read-only,read-write,owner"`
	Application Application `json:"application"`
}

// NewPersonalCredential asks for one for the caller.
type NewPersonalCredential struct {
	Access string `json:"access" enum:"read-only,read-write,owner"`
	Hours  int    `json:"hours,omitempty" minimum:"1" doc:"How long it lasts. Left out, it is what the administrator set, usually 8."`
}

// NewSuperuserCredential asks for the rights of a superuser for the caller.
type NewSuperuserCredential struct {
	Database string `json:"database" doc:"The name of the database once more, to confirm it."`
	Hours    int    `json:"hours,omitempty" minimum:"1" maximum:"24" default:"1" doc:"How long it lasts, 24 at most."`
}

// PersonalCredential is the one answer that has a password. It is given once.
type PersonalCredential struct {
	Credential
	Host     string `json:"host"`
	Port     string `json:"port"`
	User     string `json:"user"`
	Password string `json:"password" doc:"Shown this once. Nobody can look it up later."`
	URI      string `json:"uri" doc:"All of it in one line, for a desktop tool."`
	External bool   `json:"external" doc:"Whether the address can be reached from outside the cluster."`
}

// Namespace is one that may be given credentials.
type Namespace struct {
	Name    string `json:"name"`
	Accepts bool   `json:"accepts" doc:"Whether credentials can be written into it."`
}

// ConnectionOptions are what a person can choose from when they want to connect.
type ConnectionOptions struct {
	ExternalAccess     bool   `json:"externalAccess" doc:"Whether databases can be opened to addresses outside the cluster in this installation."`
	Address            string `json:"address,omitempty" doc:"The address this request came from, as an entry for allowedAddresses. Left out when it is not known." example:"203.0.113.7/32"`
	CredentialHours    int32  `json:"credentialHours" doc:"How long a person's credential lasts when they do not say."`
	MaxCredentialHours int32  `json:"maxCredentialHours" doc:"How long it can last."`
}

// from is where a request came from. Whoever sends a false header is only told what they said.
type from struct{ address string }

// Resolve reads it from the request.
func (f *from) Resolve(ctx huma.Context) []error {
	f.address = sender(ctx.Header("X-Forwarded-For"), ctx.RemoteAddr())
	return nil
}

// sender is the first address that proxies passed on, or else the one that connected.
func sender(forwarded, remote string) string {
	first, _, _ := strings.Cut(forwarded, ",")
	address, err := netip.ParseAddr(strings.TrimSpace(first))
	if err != nil {
		connected, err := netip.ParseAddrPort(remote)
		if err != nil {
			return ""
		}
		address = connected.Addr()
	}
	address = address.Unmap().WithZone("")
	return netip.PrefixFrom(address, address.BitLen()).String()
}

// OnCredential names a credential.
type OnCredential struct {
	OnDatabase
	Credential string `path:"credential" doc:"Name of the credential."`
}

func credentialOf(in string, c *v1alpha1.Credential) Credential {
	out := Credential{Project: in, Database: c.Spec.Database, Name: c.Name, Access: string(c.Spec.Access), Role: c.Status.Role, CreatedAt: c.CreationTimestamp.UTC(), Status: statusOf(c, c.Status.Status)}
	if a := c.Spec.Application; a != nil {
		out.Application = &Application{a.Namespace, a.SecretName}
	}
	if id := c.Annotations[AnnotationCreatedBy]; id != "" {
		out.CreatedBy = &Owner{id, c.Annotations[AnnotationCreatedByName]}
	}
	if p := c.Spec.Person; p != nil {
		out.Person, out.ExpiresAt = &Owner{ID: p.UserID}, timeOf(&p.ExpiresAt)
		if out.CreatedBy != nil && out.CreatedBy.ID == p.UserID {
			out.Person = out.CreatedBy
		}
	}
	return out
}

func newCredential(ctx context.Context, db *v1alpha1.Database, name, access string) *v1alpha1.Credential {
	by := caller(ctx).Person
	return &v1alpha1.Credential{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: db.Namespace, Annotations: map[string]string{AnnotationCreatedBy: by.ID, AnnotationCreatedByName: by.Name}},
		Spec: v1alpha1.CredentialSpec{Database: db.Name, Access: v1alpha1.Access(access)}}
}

func (s *server) credentials(api huma.API) {
	add(api, s, "credentials", "list-credentials", http.MethodGet, "/projects/{project}/databases/{database}/credentials", "Who and what has access to a database", http.StatusOK,
		func(ctx context.Context, in *OnDatabase) (*body[list[Credential]], error) {
			db, err := s.database(ctx, in.Project, in.Database, identity.View)
			if err != nil {
				return nil, err
			}
			var all v1alpha1.CredentialList
			if err := s.Client.List(ctx, &all, client.InNamespace(db.Namespace)); err != nil {
				return nil, err
			}
			var out []Credential
			for i := range all.Items {
				if all.Items[i].Spec.Database == db.Name {
					out = append(out, credentialOf(in.Project, &all.Items[i]))
				}
			}
			return listed(out), nil
		})
	add(api, s, "credentials", "get-credential", http.MethodGet, "/projects/{project}/databases/{database}/credentials/{credential}", "One credential, without its password", http.StatusOK,
		func(ctx context.Context, in *OnCredential) (*body[Credential], error) {
			c, err := s.credential(ctx, in, identity.View)
			if err != nil {
				return nil, err
			}
			return &body[Credential]{credentialOf(in.Project, c)}, nil
		})
	add(api, s, "credentials", "issue-credential", http.MethodPost, "/projects/{project}/databases/{database}/credentials", "Give an application access. The password goes into a Secret in its namespace, and into no answer", http.StatusCreated,
		func(ctx context.Context, in *struct {
			OnDatabase
			Body NewCredential
		}) (*body[Credential], error) {
			b := in.Body
			secret := cmp.Or(b.Application.SecretName, b.Name)
			note(ctx, func(e *history.Entry) {
				e.Target, e.Detail = b.Name, b.Access+", for the Secret "+secret+" in "+b.Application.Namespace
			})
			db, err := s.database(ctx, in.Project, in.Database, identity.ManageDatabase)
			if err != nil {
				return nil, err
			}
			c := newCredential(ctx, db, b.Name, b.Access)
			c.Spec.Application = &v1alpha1.ApplicationTarget{Namespace: b.Application.Namespace, SecretName: secret}
			if err := s.Client.Create(ctx, c); err != nil {
				return nil, err
			}
			return &body[Credential]{credentialOf(in.Project, c)}, nil
		})
	add(api, s, "credentials", "issue-personal-credential", http.MethodPost, "/projects/{project}/databases/{database}/personal-credentials", "Get access yourself, for a limited time. The answer has the password, once. Not for agents", http.StatusCreated,
		func(ctx context.Context, in *struct {
			OnDatabase
			Body NewPersonalCredential
		}) (*body[PersonalCredential], error) {
			name := "person-" + strings.ToLower(rand.Text()[:10])
			note(ctx, func(e *history.Entry) { e.Target, e.Detail = name, in.Body.Access+", for a person" })
			who := caller(ctx)
			db, err := s.database(ctx, in.Project, in.Database, identity.ManageDatabase)
			if err != nil {
				return nil, err
			}
			if who.Agent != "" || who.TokenID != "" {
				return nil, refuse(http.StatusForbidden, "a password is shown to a person only, and this request comes from %q, an agent or a program; issue a credential for an application instead, whose Secret it can use by name", who.Agent)
			}
			return s.personal(ctx, in.Project, db, name, in.Body)
		})
	add(api, s, "credentials", "issue-superuser-credential", http.MethodPost, "/projects/{project}/databases/{database}/superuser-credentials", "Become a superuser of one database for at most a day, as a platform administrator, when nothing else will do. The answer has the password, once. Not for agents", http.StatusCreated,
		func(ctx context.Context, in *struct {
			OnDatabase
			Body NewSuperuserCredential
		}) (*body[PersonalCredential], error) {
			name := "superuser-" + strings.ToLower(rand.Text()[:10])
			hours := cmp.Or(in.Body.Hours, 1)
			note(ctx, func(e *history.Entry) { e.Target, e.Detail = name, fmt.Sprintf("superuser, for %d hours", hours) })
			who := caller(ctx)
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			if who.Agent != "" || who.TokenID != "" {
				return nil, refuse(http.StatusForbidden, "only a person can be a superuser, and this request comes from %q, an agent or a program", who.Agent)
			}
			db, err := s.database(ctx, in.Project, in.Database, identity.ManageDatabase)
			if err != nil {
				return nil, err
			}
			if in.Body.Database != in.Database {
				return nil, badField("database", "to confirm it, give the name of the database, %q", in.Database)
			}
			return s.personal(ctx, in.Project, db, name, NewPersonalCredential{Access: string(v1alpha1.AccessSuperuser), Hours: hours})
		})
	add(api, s, "credentials", "rotate-credential", http.MethodPost, "/projects/{project}/databases/{database}/credentials/{credential}/rotate", "Replace the password in the role and in the Secret. The application uses it from its next start", http.StatusOK,
		func(ctx context.Context, in *OnCredential) (*body[Credential], error) {
			var c *v1alpha1.Credential
			err := s.retried(func() (err error) {
				if c, err = s.credential(ctx, in, identity.ManageDatabase); err != nil {
					return err
				}
				before := c.DeepCopy()
				c.Spec.Rotation++
				return s.Client.Patch(ctx, c, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
			})
			if err != nil {
				return nil, err
			}
			return &body[Credential]{credentialOf(in.Project, c)}, nil
		})
	add(api, s, "credentials", "revoke-credential", http.MethodDelete, "/projects/{project}/databases/{database}/credentials/{credential}", "End a credential: its sessions, its role and its Secret. What it made in the database stays", http.StatusNoContent,
		func(ctx context.Context, in *OnCredential) (*nothing, error) {
			c, err := s.credential(ctx, in, identity.ManageDatabase)
			if err != nil {
				return nil, err
			}
			if c.Spec.Access == v1alpha1.AccessSuperuser {
				// The history of the database says who ended it.
				before := c.DeepCopy()
				operation.Stamp(c, operation.Request{Operation: operation.Name(c, operation.SuperuserEnd), Type: v1alpha1.OperationSuperuserEnd, Requester: requester(caller(ctx))})
				if err := s.Client.Patch(ctx, c, client.MergeFrom(before)); err != nil {
					return nil, err
				}
			}
			return nil, s.Client.Delete(ctx, c, client.Preconditions{UID: &c.UID})
		})

	add(api, s, "credentials", "get-connection-options", http.MethodGet, "/connection-options", "What there is to choose from when you want to connect from your own machine", http.StatusOK,
		func(ctx context.Context, in *from) (*body[ConnectionOptions], error) {
			limits, err := s.limits(ctx)
			if err != nil {
				return nil, err
			}
			now := limits.Status.InForce
			return &body[ConnectionOptions]{ConnectionOptions{s.ExternalAccess, in.address, *now.CredentialHours, *now.MaxCredentialHours}}, nil
		})
	add(api, s, "credentials", "list-namespaces", http.MethodGet, "/namespaces", "The namespaces that credentials can be written into", http.StatusOK,
		func(ctx context.Context, in *struct {
			All bool `query:"all" doc:"Those that could be admitted too, as a platform administrator."`
		}) (*body[list[Namespace]], error) {
			if in.All {
				if err := s.administer(ctx); err != nil {
					return nil, err
				}
			}
			var all corev1.NamespaceList
			if err := s.Client.List(ctx, &all); err != nil {
				return nil, err
			}
			var out []Namespace
			for i := range all.Items {
				n := &all.Items[i]
				if accepts := project.Accepts(n); accepts || in.All && project.Reserved(n) == "" && n.Name != s.Namespace {
					out = append(out, Namespace{n.Name, accepts})
				}
			}
			return listed(out), nil
		})
	add(api, s, "credentials", "admit-namespace", http.MethodPut, "/namespaces/{name}", "Let credentials be written into a namespace, as a platform administrator", http.StatusOK,
		func(ctx context.Context, in *Named) (*body[Namespace], error) {
			n, err := s.namespace(ctx, in.Name)
			if err != nil {
				return nil, err
			}
			return &body[Namespace]{Namespace{n.Name, true}}, s.label(ctx, n, "true")
		})
	add(api, s, "credentials", "dismiss-namespace", http.MethodDelete, "/namespaces/{name}", "Let no more credentials be written into a namespace, as a platform administrator", http.StatusNoContent,
		func(ctx context.Context, in *Named) (*nothing, error) {
			n, err := s.namespace(ctx, in.Name)
			if err != nil {
				return nil, err
			}
			var all v1alpha1.CredentialList
			if err := s.Client.List(ctx, &all); err != nil {
				return nil, err
			}
			for _, c := range all.Items {
				if c.Spec.Application != nil && c.Spec.Application.Namespace == n.Name {
					return nil, refuse(http.StatusConflict, "the namespace %q still has the Secret of the credential %q of the database %q, among others; revoke those first", n.Name, c.Name, c.Spec.Database)
				}
			}
			return nil, s.label(ctx, n, "")
		})
}

// personal issues a credential to the caller and waits until it works, because its password
// can be told only now.
func (s *server) personal(ctx context.Context, in string, db *v1alpha1.Database, name string, asked NewPersonalCredential) (*body[PersonalCredential], error) {
	e, err := s.Engines.For(db)
	if err != nil {
		return nil, err
	}
	password := rand.Text()
	verifier, err := e.Verifier(password)
	if err != nil {
		return nil, err
	}
	limits, err := s.limits(ctx)
	if err != nil {
		return nil, err
	}
	life := time.Duration(cmp.Or(asked.Hours, int(*limits.Status.InForce.CredentialHours))) * time.Hour
	c := newCredential(ctx, db, name, asked.Access)
	if c.Spec.Access == v1alpha1.AccessSuperuser {
		operation.StampNew(c, v1alpha1.OperationSuperuser, requester(caller(ctx)))
	}
	c.Spec.Person = &v1alpha1.PersonTarget{UserID: caller(ctx).Person.ID, ExpiresAt: metav1.NewTime(time.Now().Add(life)), Verifier: verifier}
	if err := s.Client.Create(ctx, c); err != nil {
		return nil, err
	}
	told := false
	defer func() {
		if !told { // Nobody will ever know its password.
			_ = s.Client.Delete(context.WithoutCancel(ctx), c)
		}
	}()
	waiting, done := context.WithTimeout(ctx, personalTakes)
	defer done()
	for c.Status.Phase != v1alpha1.PhaseReady {
		select {
		case <-waiting.Done():
			why := "nothing has taken the request up"
			if ready := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionReady); ready != nil {
				why = ready.Message
			}
			return nil, refuse(http.StatusServiceUnavailable, "the credential did not work within %d seconds, and was withdrawn: %s", int(personalTakes.Seconds()), why)
		case <-time.After(personalLook):
		}
		if err := s.Client.Get(ctx, client.ObjectKeyFromObject(c), c); err != nil {
			return nil, err
		}
	}
	told = true
	to := e.Connection(db, c.Status.Role, password)
	outside := to.ExternalHost != ""
	if outside { // A person's own machine is out there.
		to.Host, to.Port, to.URI = to.ExternalHost, to.ExternalPort, to.ExternalURI
	}
	return &body[PersonalCredential]{PersonalCredential{credentialOf(in, c), to.Host, to.Port, to.User, to.Password, to.URI, outside}}, nil
}

func (s *server) credential(ctx context.Context, in *OnCredential, action identity.Action) (*v1alpha1.Credential, error) {
	db, err := s.database(ctx, in.Project, in.Database, action)
	if err != nil {
		return nil, err
	}
	note(ctx, func(e *history.Entry) { e.Target = in.Credential })
	var c v1alpha1.Credential
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: in.Credential}, &c); client.IgnoreNotFound(err) != nil {
		return nil, err
	} else if err != nil || c.Spec.Database != db.Name {
		return nil, refuse(http.StatusNotFound, "database %q has no credential %q", in.Database, in.Credential)
	}
	return &c, nil
}

// namespace returns one that an administrator may admit.
func (s *server) namespace(ctx context.Context, name string) (*corev1.Namespace, error) {
	if err := s.administer(ctx); err != nil {
		return nil, err
	}
	var n corev1.Namespace
	if err := s.Client.Get(ctx, client.ObjectKey{Name: name}, &n); client.IgnoreNotFound(err) != nil {
		return nil, err
	} else if err != nil {
		return nil, refuse(http.StatusNotFound, "the cluster has no namespace %q", name)
	}
	why := project.Reserved(&n)
	if n.Name == s.Namespace {
		why = "Isotope itself runs in it"
	}
	if why != "" {
		return nil, badField("name", "the namespace %q cannot be admitted, because %s", name, why)
	}
	return &n, nil
}

func (s *server) label(ctx context.Context, n *corev1.Namespace, value string) error {
	before := n.DeepCopy()
	if value == "" {
		delete(n.Labels, project.LabelAccepts)
	} else {
		metav1.SetMetaDataLabel(&n.ObjectMeta, project.LabelAccepts, value)
	}
	return s.Client.Patch(ctx, n, client.MergeFrom(before))
}
