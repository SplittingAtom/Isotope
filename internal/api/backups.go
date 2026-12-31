package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/project"
)

// Backup is a named backup.
type Backup struct {
	Project     string            `json:"project"`
	Name        string            `json:"name"`
	Database    string            `json:"database" doc:"The database it is of, which may be gone."`
	Version     string            `json:"version,omitempty" example:"18.7"`
	Size        string            `json:"size,omitempty"`
	CompletedAt *time.Time        `json:"completedAt,omitempty" doc:"The time a restore of it returns to."`
	CreatedBy   *Owner            `json:"createdBy,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	Status      Status            `json:"status"`
	Operation   *OperationSummary `json:"operation,omitempty" doc:"The operation that takes it."`
}

// NewBackup asks for one.
type NewBackup struct {
	Name     string `json:"name" minLength:"1" maxLength:"63" pattern:"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" patternDescription:"lowercase letters, digits and dashes" example:"before-launch"`
	Database string `json:"database" minLength:"1"`
}

func backupOf(in string, b *v1alpha1.Backup) Backup {
	out := Backup{Project: in, Name: b.Name, Database: b.Spec.Database, Version: b.Status.Version, CompletedAt: timeOf(b.Status.CompletedAt), CreatedAt: b.CreationTimestamp.UTC(), Status: statusOf(b, b.Status.Status)}
	if out.Operation = summaryOf(b.Status.LastOperation); out.Operation == nil {
		out.Operation = pending(operation.Request{Type: v1alpha1.OperationBackup}, operation.Name(b, operation.Backup))
	}
	if b.Status.Size != nil {
		out.Size = b.Status.Size.String()
	}
	if id := b.Annotations[AnnotationCreatedBy]; id != "" {
		out.CreatedBy = &Owner{id, b.Annotations[AnnotationCreatedByName]}
	}
	return out
}

// OnBackup names a backup.
type OnBackup struct {
	InProject
	Backup string `path:"backup" doc:"Name of the backup."`
}

func (s *server) backups(api huma.API) {
	add(api, s, "backups", "list-backups", http.MethodGet, "/projects/{project}/backups", "The named backups of a project", http.StatusOK,
		func(ctx context.Context, in *struct {
			InProject
			Database string `query:"database" doc:"Only those of this database."`
		}) (*body[list[Backup]], error) {
			p, err := s.in(ctx, in.Project, identity.View, nil)
			if err != nil {
				return nil, err
			}
			var all v1alpha1.BackupList
			if err := s.Client.List(ctx, &all, client.InNamespace(project.Namespace(p.Name))); err != nil {
				return nil, err
			}
			var out []Backup
			for i := range all.Items {
				b := &all.Items[i]
				if (in.Database == "" || in.Database == b.Spec.Database) && caller(ctx).May(identity.View, aboutBackup(p, b, nil)) {
					out = append(out, backupOf(p.Name, b))
				}
			}
			return listed(out), nil
		})
	add(api, s, "backups", "get-backup", http.MethodGet, "/projects/{project}/backups/{backup}", "One named backup", http.StatusOK,
		func(ctx context.Context, in *OnBackup) (*body[Backup], error) {
			b, err := s.backup(ctx, in, identity.View)
			if err != nil {
				return nil, err
			}
			return &body[Backup]{backupOf(in.Project, b)}, nil
		})
	add(api, s, "backups", "create-backup", http.MethodPost, "/projects/{project}/backups", "Take a backup that is kept until it is deleted", http.StatusCreated,
		func(ctx context.Context, in *struct {
			InProject
			Body NewBackup
		}) (*body[Backup], error) {
			note(ctx, func(e *history.Entry) { e.Database, e.Target = in.Body.Database, in.Body.Name })
			db, err := s.database(ctx, in.Project, in.Body.Database, identity.ManageDatabase)
			if err != nil {
				return nil, err
			}
			by := caller(ctx).Person
			b := &v1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Name: in.Body.Name, Namespace: db.Namespace, Annotations: map[string]string{AnnotationCreatedBy: by.ID, AnnotationCreatedByName: by.Name}},
				Spec: v1alpha1.BackupSpec{Database: db.Name}}
			operation.StampNew(b, v1alpha1.OperationBackup, requester(caller(ctx)))
			if err := s.Client.Create(ctx, b); err != nil {
				return nil, err
			}
			note(ctx, func(e *history.Entry) { e.Operation = operation.Name(b, operation.Backup) })
			return &body[Backup]{backupOf(in.Project, b)}, nil
		})
	add(api, s, "backups", "delete-backup", http.MethodDelete, "/projects/{project}/backups/{backup}", "Delete a named backup", http.StatusNoContent,
		func(ctx context.Context, in *OnBackup) (*nothing, error) {
			b, err := s.backup(ctx, in, identity.ManageDatabase)
			if err != nil {
				return nil, err
			}
			note(ctx, func(e *history.Entry) { e.Database = b.Spec.Database })
			return nil, s.Client.Delete(ctx, b, client.Preconditions{UID: &b.UID})
		})
}

// aboutBackup says what a backup is to the check of rights. Who created its database may manage
// it, and when that is gone, who took the backup.
func aboutBackup(p *v1alpha1.Project, b *v1alpha1.Backup, db *v1alpha1.Database) identity.Target {
	by := b.Annotations[AnnotationCreatedBy]
	if db != nil {
		by = db.Annotations[AnnotationCreatedBy]
	}
	return identity.Target{Project: p.Name, Groups: p.Spec.Groups, Database: b.Spec.Database, CreatedBy: by}
}

func (s *server) backup(ctx context.Context, in *OnBackup, action identity.Action) (*v1alpha1.Backup, error) {
	p, err := s.in(ctx, in.Project, identity.View, nil)
	if err != nil {
		return nil, err
	}
	who, missing := caller(ctx), refuse(http.StatusNotFound, "project %q has no backup %q", in.Project, in.Backup)
	var b v1alpha1.Backup
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: project.Namespace(p.Name), Name: in.Backup}, &b); client.IgnoreNotFound(err) != nil {
		return nil, err
	} else if err != nil || !who.May(identity.View, aboutBackup(p, &b, nil)) {
		return nil, missing
	}
	db := &v1alpha1.Database{}
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: b.Namespace, Name: b.Spec.Database}, db); client.IgnoreNotFound(err) != nil {
		return nil, err
	} else if err != nil || b.CreationTimestamp.Before(&db.CreationTimestamp) {
		db = nil // It is of an earlier one, which had the name.
	}
	if !who.May(action, aboutBackup(p, &b, db)) {
		return nil, s.forbidden(who, p.Spec.Groups, action)
	}
	return &b, nil
}
