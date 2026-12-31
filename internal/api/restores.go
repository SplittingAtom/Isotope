package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/project"
)

// NewRestore asks for a new database from backups.
type NewRestore struct {
	Name        string     `json:"name" minLength:"1" maxLength:"40" pattern:"^[a-z]([-a-z0-9]*[a-z0-9])?$" patternDescription:"lowercase letters, digits and dashes, starting with a letter" doc:"Name of the new database." example:"notes-restored"`
	Database    string     `json:"database" minLength:"1" doc:"The database to restore from, which may have been deleted. It is not touched."`
	Backup      string     `json:"backup,omitempty" doc:"A named backup of it."`
	PointInTime *time.Time `json:"pointInTime,omitempty" doc:"A time to restore to, to the second. Without it and without a backup, the new database is a copy of the latest state."`
	Preset      string     `json:"preset,omitempty" doc:"As in the source when left out."`
	Shape       string     `json:"shape,omitempty" enum:"single,highly-available" doc:"As in the source when left out."`
	Storage     string     `json:"storage,omitempty" doc:"As in the source when left out, and never less." example:"20Gi"`
}

// Restore is the making of a new database from backups.
type Restore struct {
	Project     string     `json:"project"`
	ID          string     `json:"id"`
	Name        string     `json:"name" doc:"The new database."`
	Database    string     `json:"database" doc:"The database it is made from."`
	Backup      string     `json:"backup,omitempty"`
	PointInTime *time.Time `json:"pointInTime,omitempty"`
	RestoredTo  *time.Time `json:"restoredTo,omitempty" doc:"The time the new database starts from."`
	CreatedAt   time.Time  `json:"createdAt"`
	Status      Status     `json:"status"`
}

// OnRestore names a restore.
type OnRestore struct {
	InProject
	Restore string `path:"restore" doc:"The id of the restore."`
}

func restoreOf(in string, r *v1alpha1.Restore) Restore {
	return Restore{Project: in, ID: r.Name, Name: r.Spec.Target.Name, Database: r.Spec.Source.Database, Backup: r.Spec.Source.Backup, PointInTime: timeOf(r.Spec.Source.PointInTime),
		RestoredTo: timeOf(r.Status.RestoredTo), CreatedAt: r.CreationTimestamp.UTC(), Status: statusOf(r, r.Status.Status)}
}

func (s *server) restores(api huma.API) {
	add(api, s, "restores", "restore-database", http.MethodPost, "/projects/{project}/restores", "Make a new database from a backup, a point in time or the latest state of another", http.StatusCreated,
		func(ctx context.Context, in *struct {
			InProject
			Body NewRestore
		}) (*body[Restore], error) {
			n := in.Body
			note(ctx, func(e *history.Entry) {
				e.Database, e.Detail = n.Name, "from the database "+n.Database
				if n.Backup != "" {
					e.Detail += ", backup " + n.Backup
				} else if n.PointInTime != nil {
					e.Detail += " at " + n.PointInTime.UTC().Format(time.RFC3339)
				}
			})
			if _, err := s.in(ctx, in.Project, identity.CreateDatabase, nil); err != nil {
				return nil, err
			}
			// Who has the copy has the data, so it takes the same rights as managing the source.
			if err := s.mayCopy(ctx, in.Project, n); err != nil {
				return nil, err
			}
			by := caller(ctx).Person
			r := &v1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{GenerateName: n.Name + "-", Namespace: project.Namespace(in.Project),
				Annotations: map[string]string{AnnotationCreatedBy: by.ID, AnnotationCreatedByName: by.Name}},
				Spec: v1alpha1.RestoreSpec{Source: v1alpha1.RestoreSource{Database: n.Database, Backup: n.Backup}, Target: v1alpha1.RestoreTarget{Name: n.Name, Preset: n.Preset, Shape: n.Shape}}}
			if n.PointInTime != nil {
				r.Spec.Source.PointInTime = &metav1.Time{Time: n.PointInTime.Truncate(time.Second)}
			}
			var err error
			if r.Spec.Target.Storage, err = amount("storage", n.Storage); err != nil {
				return nil, err
			}
			operation.StampNew(r, v1alpha1.OperationRestore, requester(caller(ctx)))
			if err := s.Client.Create(ctx, r); err != nil {
				return nil, err
			}
			return &body[Restore]{restoreOf(in.Project, r)}, nil
		})
	add(api, s, "restores", "list-restores", http.MethodGet, "/projects/{project}/restores", "The restores of a project", http.StatusOK,
		func(ctx context.Context, in *InProject) (*body[list[Restore]], error) {
			p, err := s.in(ctx, in.Project, identity.View, nil)
			if err != nil {
				return nil, err
			}
			var all v1alpha1.RestoreList
			if err := s.Client.List(ctx, &all, client.InNamespace(project.Namespace(p.Name))); err != nil {
				return nil, err
			}
			var out []Restore
			for i := range all.Items {
				if r := &all.Items[i]; caller(ctx).May(identity.View, aboutRestore(p, r)) {
					out = append(out, restoreOf(p.Name, r))
				}
			}
			return listed(out), nil
		})
	add(api, s, "restores", "get-restore", http.MethodGet, "/projects/{project}/restores/{restore}", "How far a restore is", http.StatusOK,
		func(ctx context.Context, in *OnRestore) (*body[Restore], error) {
			p, err := s.in(ctx, in.Project, identity.View, nil)
			if err != nil {
				return nil, err
			}
			var r v1alpha1.Restore
			err = s.Client.Get(ctx, client.ObjectKey{Namespace: project.Namespace(p.Name), Name: in.Restore}, &r)
			if client.IgnoreNotFound(err) != nil {
				return nil, err
			} else if err != nil || !caller(ctx).May(identity.View, aboutRestore(p, &r)) {
				return nil, refuse(http.StatusNotFound, "project %q has no restore %q", in.Project, in.Restore)
			}
			return &body[Restore]{restoreOf(p.Name, &r)}, nil
		})
}

func aboutRestore(p *v1alpha1.Project, r *v1alpha1.Restore) identity.Target {
	return identity.Target{Project: p.Name, Groups: p.Spec.Groups, Database: r.Spec.Target.Name}
}

// mayCopy checks the caller's rights on what is restored.
func (s *server) mayCopy(ctx context.Context, in string, n NewRestore) error {
	if n.Backup != "" {
		b, err := s.backup(ctx, &OnBackup{InProject{in}, n.Backup}, identity.ManageDatabase)
		if err == nil && b.Spec.Database != n.Database {
			return refuse(http.StatusUnprocessableEntity, "the backup %q is of the database %q, and not of %q", b.Name, b.Spec.Database, n.Database)
		}
		return err
	}
	key := client.ObjectKey{Namespace: project.Namespace(in), Name: n.Database}
	var d v1alpha1.DeletedDatabase
	err := s.Client.Get(ctx, key, &d)
	if apierrors.IsNotFound(err) {
		_, err := s.database(ctx, in, n.Database, identity.ManageDatabase)
		return err
	} else if err != nil {
		return err
	}
	p, err := s.in(ctx, in, identity.View, nil)
	if err != nil {
		return err
	}
	target := identity.Target{Project: p.Name, Groups: p.Spec.Groups, Database: d.Name, CreatedBy: d.Annotations[AnnotationCreatedBy]}
	if who := caller(ctx); !who.May(identity.ManageDatabase, target) {
		return s.forbidden(who, p.Spec.Groups, identity.ManageDatabase)
	}
	return nil
}
