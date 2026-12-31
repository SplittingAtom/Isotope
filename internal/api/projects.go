package api

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
)

// Groups binds Catalyst groups to the roles of a project.
type Groups struct {
	Owners  []string `json:"owners,omitempty" maxItems:"50" doc:"Catalyst groups whose people own the project."`
	Members []string `json:"members,omitempty" maxItems:"50" doc:"Catalyst groups whose people create databases and manage their own."`
	Viewers []string `json:"viewers,omitempty" maxItems:"50" doc:"Catalyst groups whose people can look, and not connect or change."`
}

// Quota is an amount of each thing a project is limited in.
type Quota struct {
	CPU       string `json:"cpu,omitempty" example:"8" doc:"Processors of all running instances together."`
	Memory    string `json:"memory,omitempty" example:"16Gi"`
	Storage   string `json:"storage,omitempty" example:"200Gi" doc:"Storage of all instances together, stopped ones too."`
	Databases *int32 `json:"databases,omitempty" minimum:"0" example:"10"`
}

// Window is when work that interrupts a database may start.
type Window struct {
	Day      string `json:"day" enum:"monday,tuesday,wednesday,thursday,friday,saturday,sunday"`
	StartUTC string `json:"startUTC" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$" patternDescription:"a time of day such as 02:00" example:"02:00"`
}

// Project is a tenant with its databases.
type Project struct {
	Name              string    `json:"name"`
	Role              string    `json:"role" enum:"viewer,member,owner,administrator" doc:"Your role in the project."`
	Groups            Groups    `json:"groups"`
	Quota             Quota     `json:"quota" doc:"The limits in force."`
	OwnQuota          Quota     `json:"ownQuota" doc:"The limits that were set for this project. The rest are the installation's defaults."`
	Used              Quota     `json:"used" doc:"What the project's databases use of them."`
	ObjectStore       string    `json:"objectStore,omitempty" doc:"Where the backups go. Without one, the project cannot have databases."`
	MaintenanceWindow *Window   `json:"maintenanceWindow,omitempty" doc:"The default for the project's databases."`
	CreatedAt         time.Time `json:"createdAt"`
	Status            Status    `json:"status"`
}

// NewProject asks for one.
type NewProject struct {
	Name              string  `json:"name" minLength:"1" maxLength:"40" pattern:"^[a-z]([-a-z0-9]*[a-z0-9])?$" patternDescription:"lowercase letters, digits and dashes, starting with a letter" example:"team-apps"`
	Groups            Groups  `json:"groups,omitempty"`
	Quota             Quota   `json:"quota,omitempty" doc:"A limit left out is the installation's default."`
	ObjectStore       string  `json:"objectStore,omitempty"`
	MaintenanceWindow *Window `json:"maintenanceWindow,omitempty"`
}

// ProjectChange changes what it has, and leaves the rest.
type ProjectChange struct {
	Groups            *Groups `json:"groups,omitempty" doc:"Replaces all three lists. For owners."`
	MaintenanceWindow *Window `json:"maintenanceWindow,omitempty" doc:"For owners."`
	Quota             *Quota  `json:"quota,omitempty" doc:"Replaces every limit. For platform administrators."`
	ObjectStore       *string `json:"objectStore,omitempty" doc:"For platform administrators."`
}

func roleName(r identity.Role) string {
	if r == identity.RoleAdministrator {
		return "administrator"
	}
	return r.String()
}

func quotaOf(q v1alpha1.Quota) Quota {
	text := func(q *resource.Quantity) string {
		if q == nil {
			return ""
		}
		return q.String()
	}
	return Quota{text(q.CPU), text(q.Memory), text(q.Storage), q.Databases}
}

// amount reads a quantity, or nothing from an empty string.
func amount(field, value string) (*resource.Quantity, error) {
	if value == "" {
		return nil, nil
	}
	q, err := resource.ParseQuantity(value)
	if err != nil {
		return nil, badField(field, "%s is %q; give an amount such as 10Gi, or 500m for processors", field, value)
	}
	return &q, nil
}

func (q Quota) spec(field string) (out v1alpha1.Quota, err error) {
	if out.CPU, err = amount(field+".cpu", q.CPU); err != nil {
		return out, err
	}
	if out.Memory, err = amount(field+".memory", q.Memory); err != nil {
		return out, err
	}
	out.Storage, err = amount(field+".storage", q.Storage)
	out.Databases = q.Databases
	return out, err
}

func windowOf(w *v1alpha1.MaintenanceWindow) *Window {
	if w == nil {
		return nil
	}
	return &Window{w.Day, w.StartUTC}
}

func (w *Window) spec() *v1alpha1.MaintenanceWindow {
	if w == nil {
		return nil
	}
	return &v1alpha1.MaintenanceWindow{Day: w.Day, StartUTC: w.StartUTC}
}

func projectOf(who identity.Principal, p *v1alpha1.Project) Project {
	g := p.Spec.Groups
	return Project{Name: p.Name, Role: roleName(who.RoleIn(g)), Groups: Groups{g.Owners, g.Members, g.Viewers}, Quota: quotaOf(p.Status.Quota), OwnQuota: quotaOf(p.Spec.Quota), Used: quotaOf(p.Status.Used),
		ObjectStore: p.Spec.ObjectStore, MaintenanceWindow: windowOf(p.Spec.MaintenanceWindow), CreatedAt: p.CreationTimestamp.UTC(), Status: statusOf(p, p.Status.Status)}
}

// InProject is the part of an address that names a project. The library reads the parts of an
// address only from exported types.
type InProject struct {
	Project string `path:"project" doc:"Name of the project."`
}

func (s *server) projects(api huma.API) {
	add(api, s, "projects", "list-projects", http.MethodGet, "/projects", "The projects you have a role in", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[list[Project]], error) {
			var all v1alpha1.ProjectList
			if err := s.Client.List(ctx, &all); err != nil {
				return nil, err
			}
			var out []Project
			who := caller(ctx)
			for i := range all.Items {
				if visible(who, &all.Items[i]) {
					out = append(out, projectOf(who, &all.Items[i]))
				}
			}
			return listed(out), nil
		})
	add(api, s, "projects", "get-project", http.MethodGet, "/projects/{project}", "One project, with its quota and use", http.StatusOK,
		func(ctx context.Context, in *InProject) (*body[Project], error) {
			p, err := s.in(ctx, in.Project, identity.View, nil)
			if err != nil {
				return nil, err
			}
			return &body[Project]{projectOf(caller(ctx), p)}, nil
		})
	add(api, s, "projects", "create-project", http.MethodPost, "/projects", "Create a project, as a platform administrator", http.StatusCreated,
		func(ctx context.Context, in *struct{ Body NewProject }) (*body[Project], error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			note(ctx, func(e *history.Entry) {
				e.Project = in.Body.Name
				e.Detail = projectDetail(&in.Body.Groups, in.Body.MaintenanceWindow, &in.Body.Quota, &in.Body.ObjectStore)
			})
			quota, err := in.Body.Quota.spec("quota")
			if err != nil {
				return nil, err
			}
			g := in.Body.Groups
			p := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: in.Body.Name}, Spec: v1alpha1.ProjectSpec{Groups: v1alpha1.GroupBindings{Owners: g.Owners, Members: g.Members, Viewers: g.Viewers},
				Quota: quota, ObjectStore: in.Body.ObjectStore, MaintenanceWindow: in.Body.MaintenanceWindow.spec()}}
			if err := s.Client.Create(ctx, p); err != nil {
				return nil, err
			}
			return &body[Project]{projectOf(caller(ctx), p)}, nil
		})
	add(api, s, "projects", "update-project", http.MethodPatch, "/projects/{project}", "Change a project", http.StatusOK,
		func(ctx context.Context, in *struct {
			InProject
			Body ProjectChange
		}) (*body[Project], error) {
			note(ctx, func(e *history.Entry) {
				e.Detail = projectDetail(in.Body.Groups, in.Body.MaintenanceWindow, in.Body.Quota, in.Body.ObjectStore)
			})
			var p *v1alpha1.Project
			err := s.retried(func() (err error) {
				if p, err = s.in(ctx, in.Project, identity.ManageProject, nil); err != nil {
					return err
				}
				if in.Body.Quota != nil || in.Body.ObjectStore != nil {
					if err := s.administer(ctx); err != nil {
						return err
					}
				}
				before := p.DeepCopy()
				if g := in.Body.Groups; g != nil {
					p.Spec.Groups = v1alpha1.GroupBindings{Owners: g.Owners, Members: g.Members, Viewers: g.Viewers}
				}
				if in.Body.MaintenanceWindow != nil {
					p.Spec.MaintenanceWindow = in.Body.MaintenanceWindow.spec()
				}
				if in.Body.Quota != nil {
					if p.Spec.Quota, err = in.Body.Quota.spec("quota"); err != nil {
						return err
					}
				}
				if in.Body.ObjectStore != nil {
					p.Spec.ObjectStore = *in.Body.ObjectStore
				}
				return s.change(ctx, p, before)
			})
			if err != nil {
				return nil, err
			}
			return &body[Project]{projectOf(caller(ctx), p)}, nil
		})
	add(api, s, "projects", "delete-project", http.MethodDelete, "/projects/{project}", "Delete an empty project, as a platform administrator", http.StatusNoContent,
		func(ctx context.Context, in *InProject) (*nothing, error) {
			p, err := s.in(ctx, in.Project, identity.Administer, nil)
			if err != nil {
				return nil, err
			}
			return nil, s.Client.Delete(ctx, p)
		})
}

// projectDetail says what was asked for of a project.
func projectDetail(groups *Groups, window *Window, quota *Quota, store *string) string {
	var said []string
	if groups != nil {
		said = append(said, fmt.Sprintf("owners %q, members %q, viewers %q", groups.Owners, groups.Members, groups.Viewers))
	}
	if window != nil {
		said = append(said, "maintenance window "+window.Day+" "+window.StartUTC)
	}
	if quota != nil {
		databases := "default"
		if quota.Databases != nil {
			databases = fmt.Sprint(*quota.Databases)
		}
		said = append(said, fmt.Sprintf("quota: CPU %s, memory %s, storage %s, databases %s", cmp.Or(quota.CPU, "default"), cmp.Or(quota.Memory, "default"), cmp.Or(quota.Storage, "default"), databases))
	}
	if store != nil {
		said = append(said, "object store "+cmp.Or(*store, "none"))
	}
	return strings.Join(said, "; ")
}

// change writes what differs, and refuses when somebody else wrote since it was read.
func (s *server) change(ctx context.Context, object, before client.Object) error {
	return s.Client.Patch(ctx, object, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}
