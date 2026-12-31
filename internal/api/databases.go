package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/project"
)

// BackupPolicy is what can be chosen about the backups every database has.
type BackupPolicy struct {
	RetentionDays int32 `json:"retentionDays" minimum:"1" doc:"How many days back the database can be restored to."`
}

// Exposure is about access from outside the cluster.
type Exposure struct {
	External         bool     `json:"external"`
	AllowedAddresses []string `json:"allowedAddresses,omitempty" maxItems:"50" example:"[\"203.0.113.7/32\"]" doc:"Address ranges that may connect. Needed when external is on."`
}

// Postgres is what only Postgres has.
type Postgres struct {
	Version    string            `json:"version" example:"18" doc:"Major version. The catalog lists those on offer."`
	Extensions []string          `json:"extensions,omitempty" doc:"Extensions to have enabled. The catalog lists those on offer."`
	Parameters map[string]string `json:"parameters,omitempty" doc:"Settings that differ from their default."`
}

// Owner is the person who created something.
type Owner struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Endpoints are the addresses inside the cluster, which never change, and the one from outside.
type Endpoints struct {
	Pooled   string `json:"pooled" doc:"For applications."`
	Direct   string `json:"direct" doc:"For tools that need a session of their own."`
	ReadOnly string `json:"readOnly,omitempty" doc:"The replicas, when there are any."`
	External string `json:"external,omitempty" doc:"Host and port from outside the cluster, for the allowed addresses only, while external access is on."`
}

// Recovery says how well a database is backed up.
type Recovery struct {
	EarliestPoint        *time.Time `json:"earliestPoint,omitempty"`
	LatestPoint          *time.Time `json:"latestPoint,omitempty"`
	LastBackupAt         *time.Time `json:"lastBackupAt,omitempty"`
	LastArchivedPosition string     `json:"lastArchivedPosition,omitempty"`
}

// Database is one Postgres database.
type Database struct {
	Project            string            `json:"project"`
	Name               string            `json:"name"`
	Engine             string            `json:"engine" enum:"postgres"`
	Flavor             string            `json:"flavor" enum:"standard,vector"`
	Preset             string            `json:"preset"`
	Storage            string            `json:"storage"`
	StorageGrowthLimit string            `json:"storageGrowthLimit,omitempty"`
	StorageUsedPercent int32             `json:"storageUsedPercent" doc:"How full the storage is."`
	StorageWarning     string            `json:"storageWarning,omitempty" doc:"What is wrong when the storage is nearly full, and what to do."`
	BackupWarning      string            `json:"backupWarning,omitempty" doc:"What is wrong with its backups, for people. Left out while they work."`
	Shape              string            `json:"shape" enum:"single,highly-available"`
	ReadReplicas       int32             `json:"readReplicas"`
	State              string            `json:"state" enum:"running,stopped" doc:"The state it should be in."`
	DeletionProtection bool              `json:"deletionProtection"`
	Backup             BackupPolicy      `json:"backup"`
	MaintenanceWindow  *Window           `json:"maintenanceWindow,omitempty" doc:"Left out, the project's applies."`
	Exposure           Exposure          `json:"exposure"`
	Postgres           Postgres          `json:"postgres"`
	CreatedBy          *Owner            `json:"createdBy,omitempty"`
	CreatedAt          time.Time         `json:"createdAt"`
	CanManage          bool              `json:"canManage" doc:"Whether you may change it."`
	SQLAccess          string            `json:"sqlAccess" enum:"none,read-only,read-write,owner" doc:"What you may do with SQL in it."`
	SQLWriters         []string          `json:"sqlWriters,omitempty" doc:"The email addresses of the members who may change its data with SQL, without managing it."`
	RunningVersion     string            `json:"runningVersion,omitempty" example:"18.7"`
	Upgrade            *Upgrade          `json:"upgrade,omitempty" doc:"The minor upgrade that waits for the maintenance window."`
	MajorUpgrade       *MajorUpgrade     `json:"majorUpgrade,omitempty" doc:"The last upgrade to another major version, or the one that is running."`
	Rehearsal          bool              `json:"rehearsal,omitempty" doc:"Set on the copy that an upgrade is rehearsed on. It is removed when that is over."`
	UpgradeNotBefore   *time.Time        `json:"upgradeNotBefore,omitempty" doc:"Until when it was put off."`
	Instances          int32             `json:"instances"`
	ReadyInstances     int32             `json:"readyInstances"`
	Endpoints          *Endpoints        `json:"endpoints,omitempty"`
	Recovery           *Recovery         `json:"recovery,omitempty"`
	Status             Status            `json:"status"`
	Operation          *OperationSummary `json:"operation,omitempty" doc:"The change that is running, or the last one. Only one runs at a time."`
}

// NewDatabase asks for one.
type NewDatabase struct {
	Name               string        `json:"name" minLength:"1" maxLength:"40" example:"notes"`
	Flavor             string        `json:"flavor,omitempty" enum:"standard,vector" default:"standard" doc:"vector comes with the vector extension and memory settings for it."`
	Preset             string        `json:"preset" minLength:"1" example:"small" doc:"Compute size. The presets are listed at /presets."`
	Storage            string        `json:"storage" example:"10Gi" doc:"Storage of each instance. It can grow and never shrink."`
	StorageGrowthLimit string        `json:"storageGrowthLimit,omitempty" example:"50Gi" doc:"Turns on automatic growth, up to this size."`
	Shape              string        `json:"shape,omitempty" enum:"single,highly-available" default:"single"`
	ReadReplicas       int32         `json:"readReplicas,omitempty" minimum:"0" maximum:"5"`
	DeletionProtection *bool         `json:"deletionProtection,omitempty" doc:"Left out, it is on for highly-available and off for single."`
	Backup             *BackupPolicy `json:"backup,omitempty" doc:"Left out, backups are kept for 7 days."`
	MaintenanceWindow  *Window       `json:"maintenanceWindow,omitempty"`
	Exposure           *Exposure     `json:"exposure,omitempty"`
	Postgres           Postgres      `json:"postgres"`
}

// PostgresChange changes what it has.
type PostgresChange struct {
	Extensions *[]string          `json:"extensions,omitempty" doc:"Replaces the list."`
	Parameters *map[string]string `json:"parameters,omitempty" doc:"Replaces all of them."`
}

// DatabaseChange changes what it has, and leaves the rest.
type DatabaseChange struct {
	Preset             *string         `json:"preset,omitempty" minLength:"1"`
	Storage            *string         `json:"storage,omitempty" minLength:"1"`
	StorageGrowthLimit *string         `json:"storageGrowthLimit,omitempty" doc:"An empty text turns automatic growth off."`
	Shape              *string         `json:"shape,omitempty" enum:"single,highly-available"`
	ReadReplicas       *int32          `json:"readReplicas,omitempty" minimum:"0" maximum:"5"`
	State              *string         `json:"state,omitempty" enum:"running,stopped" doc:"Stops or starts it. A stopped database keeps its data, backups and endpoints."`
	DeletionProtection *bool           `json:"deletionProtection,omitempty"`
	Backup             *BackupPolicy   `json:"backup,omitempty"`
	MaintenanceWindow  *Window         `json:"maintenanceWindow,omitempty"`
	Exposure           *Exposure       `json:"exposure,omitempty"`
	SQLWriters         *[]string       `json:"sqlWriters,omitempty" doc:"The email addresses of the members who may change its data with SQL, besides whoever manages it. The list replaces the present one."`
	Postgres           *PostgresChange `json:"postgres,omitempty"`
}

// previewChange is the one request with a body that changes nothing, and so is not audited.
const previewChange = "preview-database-change"

// runSQL has a record of its own, with the statement.
const runSQL = "run-sql"

// Preview says what a change would do.
type Preview struct {
	Operation string   `json:"operation,omitempty" doc:"The type of operation it would be. Left out when nothing would change."`
	Changes   string   `json:"changes" doc:"What would change."`
	Restarts  bool     `json:"restarts" doc:"Whether the database restarts. With replicas, one takes over and connections are interrupted for seconds."`
	Because   []string `json:"because" nullable:"false" doc:"Why it restarts."`
}

func databaseOf(who identity.Principal, p *v1alpha1.Project, db *v1alpha1.Database) Database {
	spec := db.Spec
	out := Database{Project: p.Name, Name: db.Name, Engine: string(spec.Engine), Flavor: spec.Flavor, Preset: spec.Preset, Storage: spec.Storage.String(), Shape: spec.Shape,
		ReadReplicas: spec.ReadReplicas, State: spec.State, DeletionProtection: spec.Protected(), Backup: BackupPolicy{spec.Backup.RetentionDays},
		MaintenanceWindow: windowOf(spec.MaintenanceWindow), Exposure: Exposure{spec.Exposure.External, spec.Exposure.AllowedAddresses}, CreatedAt: db.CreationTimestamp.UTC(),
		CanManage:      who.May(identity.ManageDatabase, identity.Target{Project: p.Name, Groups: p.Spec.Groups, Database: db.Name, CreatedBy: db.Annotations[AnnotationCreatedBy]}),
		SQLAccess:      cmp.Or(string(sqlAccess(who, p, db)), "none"),
		SQLWriters:     spec.SQLWriters,
		RunningVersion: db.Status.Version, Instances: db.Status.Instances, ReadyInstances: db.Status.ReadyInstances, Status: statusOf(db, db.Status.Status), Operation: current(db)}
	out.StorageUsedPercent = db.Status.StorageUsedPercent
	out.Upgrade, out.UpgradeNotBefore = upgradeOf(db.Status.Upgrade), timeOf(spec.UpgradeNotBefore)
	if storage := meta.FindStatusCondition(db.Status.Conditions, v1alpha1.ConditionStorage); storage != nil && storage.Status == metav1.ConditionFalse {
		out.StorageWarning = storage.Message
	}
	if backups := meta.FindStatusCondition(db.Status.Conditions, v1alpha1.ConditionBackups); backups != nil && backups.Status == metav1.ConditionFalse {
		out.BackupWarning = backups.Message
	}
	if spec.StorageGrowthLimit != nil {
		out.StorageGrowthLimit = spec.StorageGrowthLimit.String()
	}
	if spec.Postgres != nil {
		out.Postgres = Postgres{spec.Postgres.Version, spec.Postgres.Extensions, spec.Postgres.Parameters}
	}
	out.MajorUpgrade, out.Rehearsal = majorUpgradeOf(db.Status.MajorUpgrade), db.Annotations[v1alpha1.AnnotationRehearsal] != ""
	if id := db.Annotations[AnnotationCreatedBy]; id != "" {
		out.CreatedBy = &Owner{id, db.Annotations[AnnotationCreatedByName]}
	}
	if e := db.Status.Endpoints; e != nil {
		out.Endpoints = &Endpoints{e.Pooled, e.Direct, e.ReadOnly, e.External}
	}
	if r := db.Status.Recovery; r != nil {
		out.Recovery = &Recovery{timeOf(r.EarliestPoint), timeOf(r.LatestPoint), timeOf(r.LastBackupAt), r.LastArchivedPosition}
	}
	return out
}

// OnDatabase names a database.
type OnDatabase struct {
	InProject
	Database string `path:"database" doc:"Name of the database."`
}

func (s *server) databases(api huma.API) {
	add(api, s, "databases", "list-all-databases", http.MethodGet, "/databases", "The databases of every project you have a role in", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[list[Database]], error) {
			var projects v1alpha1.ProjectList
			if err := s.Client.List(ctx, &projects); err != nil {
				return nil, err
			}
			var all v1alpha1.DatabaseList
			if err := s.Client.List(ctx, &all); err != nil {
				return nil, err
			}
			who, byNamespace := caller(ctx), map[string]*v1alpha1.Project{}
			for i := range projects.Items {
				if p := &projects.Items[i]; visible(who, p) {
					byNamespace[project.Namespace(p.Name)] = p
				}
			}
			var out []Database
			for i := range all.Items {
				db := &all.Items[i]
				if p := byNamespace[db.Namespace]; p != nil && mayView(who, p, db) {
					out = append(out, databaseOf(who, p, db))
				}
			}
			return listed(out), nil
		})
	add(api, s, "databases", "list-databases", http.MethodGet, "/projects/{project}/databases", "The databases of a project", http.StatusOK,
		func(ctx context.Context, in *InProject) (*body[list[Database]], error) {
			p, err := s.in(ctx, in.Project, identity.View, nil)
			if err != nil {
				return nil, err
			}
			var all v1alpha1.DatabaseList
			if err := s.Client.List(ctx, &all, client.InNamespace(project.Namespace(p.Name))); err != nil {
				return nil, err
			}
			var out []Database
			for i := range all.Items {
				if db := &all.Items[i]; mayView(caller(ctx), p, db) {
					out = append(out, databaseOf(caller(ctx), p, db))
				}
			}
			return listed(out), nil
		})
	add(api, s, "databases", "get-database", http.MethodGet, "/projects/{project}/databases/{database}", "One database", http.StatusOK,
		func(ctx context.Context, in *OnDatabase) (*body[Database], error) {
			db, err := s.database(ctx, in.Project, in.Database, identity.View)
			if err != nil {
				return nil, err
			}
			return s.answer(ctx, in.Project, db)
		})
	add(api, s, "databases", "create-database", http.MethodPost, "/projects/{project}/databases", "Create a database", http.StatusCreated,
		func(ctx context.Context, in *struct {
			InProject
			Body NewDatabase
		}) (*body[Database], error) {
			note(ctx, func(e *history.Entry) { e.Database, e.Detail = in.Body.Name, described(in.Body) })
			if _, err := s.in(ctx, in.Project, identity.CreateDatabase, nil); err != nil {
				return nil, err
			}
			retention, err := s.usualRetention(ctx)
			if err != nil {
				return nil, err
			}
			db, err := in.Body.database(caller(ctx).Person, retention)
			if err != nil {
				return nil, err
			}
			db.Namespace = project.Namespace(in.Project)
			operation.StampNew(db, v1alpha1.OperationCreate, requester(caller(ctx)))
			if err := s.Client.Create(ctx, db); apierrors.IsNotFound(err) {
				// The project is there, and its namespace is not yet.
				return nil, refuse(http.StatusConflict, "the project %q is still being set up; try again in a few seconds", in.Project)
			} else if err != nil {
				return nil, err
			}
			note(ctx, func(e *history.Entry) { e.Operation = operation.Change(db, db.Generation) })
			return s.answer(ctx, in.Project, db)
		})
	add(api, s, "databases", "update-database", http.MethodPatch, "/projects/{project}/databases/{database}", "Change, stop or start a database", http.StatusOK,
		func(ctx context.Context, in *struct {
			OnDatabase
			Body DatabaseChange
		}) (*body[Database], error) {
			return s.alter(ctx, in.OnDatabase, func(db *v1alpha1.Database) error { return in.Body.apply(&db.Spec) })
		})
	add(api, s, "databases", "apply-upgrade", http.MethodPost, "/projects/{project}/databases/{database}/upgrade", "Apply a waiting minor upgrade now, and not in the maintenance window. It restarts the database", http.StatusOK,
		func(ctx context.Context, in *OnDatabase) (*body[Database], error) {
			return s.alter(ctx, *in, func(db *v1alpha1.Database) error {
				if db.Status.Upgrade == nil || db.Spec.Postgres == nil {
					return refuse(http.StatusConflict, "there is no upgrade for the database %q; it runs Postgres %s", db.Name, db.Status.Version)
				}
				db.Spec.Postgres.Release = db.Status.Upgrade.Release
				// An earlier deferral was for this one, and not for the next.
				db.Spec.UpgradeNotBefore = nil
				return nil
			})
		})
	add(api, s, "databases", "defer-upgrade", http.MethodPost, "/projects/{project}/databases/{database}/upgrade/deferral", "Put a waiting minor upgrade off", http.StatusOK,
		func(ctx context.Context, in *struct {
			OnDatabase
			Body Deferral
		}) (*body[Database], error) {
			return s.alter(ctx, in.OnDatabase, func(db *v1alpha1.Database) error {
				if db.Status.Upgrade == nil && !in.Body.Until.After(time.Now()) && db.Spec.UpgradeNotBefore == nil {
					return refuse(http.StatusConflict, "no upgrade is waiting for the database %q, and none was put off", db.Name)
				}
				db.Spec.UpgradeNotBefore = nil
				if in.Body.Until.After(time.Now()) {
					db.Spec.UpgradeNotBefore = &metav1.Time{Time: in.Body.Until.Truncate(time.Second)}
				}
				return nil
			})
		})
	add(api, s, "databases", previewChange, http.MethodPost, "/projects/{project}/databases/{database}/preview", "What a change would do, and whether it restarts the database, without making it", http.StatusOK,
		func(ctx context.Context, in *struct {
			OnDatabase
			Body DatabaseChange
		}) (*body[Preview], error) {
			db, err := s.database(ctx, in.Project, in.Database, identity.ManageDatabase)
			if err != nil {
				return nil, err
			}
			before := db.DeepCopy()
			if err := in.Body.apply(&db.Spec); err != nil {
				return nil, err
			}
			wanted := db.DeepCopy()
			// The same checks as for the change itself.
			if err := s.Client.Patch(ctx, db, client.MergeFrom(before), client.DryRunAll); err != nil {
				return nil, err
			}
			e, err := s.Engines.For(before)
			if err != nil {
				return nil, err
			}
			because, err := e.Restarts(ctx, s.Client, before, wanted)
			if err != nil {
				return nil, err
			}
			if because == nil {
				because = []string{}
			}
			return &body[Preview]{Preview{string(operation.TypeOf(&before.Spec, &wanted.Spec)), differences(&before.Spec, &wanted.Spec), len(because) > 0, because}}, nil
		})
	add(api, s, "databases", "delete-database", http.MethodDelete, "/projects/{project}/databases/{database}", "Delete a database. Its last changes are backed up first, and it can be restored until its backups expire. The answer has the operation, to follow it", http.StatusAccepted,
		func(ctx context.Context, in *OnDatabase) (*body[OperationSummary], error) {
			var db *v1alpha1.Database
			err := s.retried(func() (err error) {
				if db, err = s.database(ctx, in.Project, in.Database, identity.ManageDatabase); err != nil || !db.DeletionTimestamp.IsZero() {
					return err
				}
				if db.Spec.Protected() {
					return refuse(http.StatusConflict, "deletion protection is on for the database %q; turn it off first, with deletionProtection false", db.Name)
				}
				// Who asked goes first. If the delete then fails, nobody has been told that it is done.
				before := db.DeepCopy()
				operation.Stamp(db, operation.Request{Operation: operation.Name(db, operation.Delete), Type: v1alpha1.OperationDelete, Requester: requester(caller(ctx))})
				if err := s.change(ctx, db, before); err != nil {
					return err
				}
				return s.Client.Delete(ctx, db, client.Preconditions{UID: &db.UID})
			})
			if err != nil {
				return nil, err
			}
			name := operation.Name(db, operation.Delete)
			note(ctx, func(e *history.Entry) { e.Operation = name })
			if last := db.Status.LastOperation; last != nil && last.Name == name {
				return &body[OperationSummary]{*summaryOf(last)}, nil
			}
			return &body[OperationSummary]{*pending(operation.Request{Type: v1alpha1.OperationDelete}, name)}, nil
		})
	add(api, s, "databases", "list-deleted-databases", http.MethodGet, "/projects/{project}/deleted-databases", "What can still be restored of a project's deleted databases, and of others from before a major upgrade", http.StatusOK,
		func(ctx context.Context, in *InProject) (*body[list[DeletedDatabase]], error) {
			p, err := s.in(ctx, in.Project, identity.View, nil)
			if err != nil {
				return nil, err
			}
			var all v1alpha1.DeletedDatabaseList
			if err := s.Client.List(ctx, &all, client.InNamespace(project.Namespace(p.Name))); err != nil {
				return nil, err
			}
			var out []DeletedDatabase
			for i := range all.Items {
				d := &all.Items[i]
				if !caller(ctx).May(identity.View, identity.Target{Project: p.Name, Groups: p.Spec.Groups, Database: d.Name}) {
					continue
				}
				out = append(out, DeletedDatabase{Project: p.Name, Name: d.Name, Database: d.Spec.Name, UpgradedTo: d.Spec.UpgradedTo, Version: d.Spec.Version, DeletedAt: d.Spec.DeletedAt.UTC(), ExpiresAt: d.Spec.ExpiresAt.UTC(),
					EarliestPoint: timeOf(d.Spec.EarliestPoint), LatestPoint: timeOf(d.Spec.LatestPoint)})
			}
			return listed(out), nil
		})
}

// Upgrade is a minor upgrade that waits for the database's maintenance window.
type Upgrade struct {
	Version         string    `json:"version" doc:"What it brings." example:"18.8"`
	Since           time.Time `json:"since" doc:"When an upgrade was first there."`
	DueAt           time.Time `json:"dueAt" doc:"When it is applied."`
	DeferrableUntil time.Time `json:"deferrableUntil" doc:"How far it can be put off."`
}

func upgradeOf(u *v1alpha1.UpgradeStatus) *Upgrade {
	if u == nil {
		return nil
	}
	return &Upgrade{u.Version, u.Since.UTC(), u.DueAt.UTC(), u.DeferrableUntil.UTC()}
}

// Deferral says until when.
type Deferral struct {
	Until time.Time `json:"until" doc:"The upgrade comes in the first maintenance window from then on. A time that has passed takes an earlier deferral back."`
}

// alter changes a database's spec, as an operation of the caller.
func (s *server) alter(ctx context.Context, in OnDatabase, change func(*v1alpha1.Database) error) (*body[Database], error) {
	var db *v1alpha1.Database
	err := s.retried(func() (err error) {
		if db, err = s.database(ctx, in.Project, in.Database, identity.ManageDatabase); err != nil {
			return err
		}
		before := db.DeepCopy()
		if err := change(db); err != nil {
			return err
		}
		note(ctx, func(e *history.Entry) { e.Detail = differences(&before.Spec, &db.Spec) })
		name := stampChange(caller(ctx), before, db)
		if name == "" {
			return nil
		}
		if err := s.change(ctx, db, before); err != nil {
			return err
		}
		note(ctx, func(e *history.Entry) { e.Operation = name })
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.answer(ctx, in.Project, db)
}

// DeletedDatabase is one whose backups are still there.
type DeletedDatabase struct {
	Project       string     `json:"project"`
	Name          string     `json:"name" doc:"The name it had. No other database can have it until the backups expire."`
	Database      string     `json:"database,omitempty" doc:"Set when this is no deleted database, but this one as it was before an upgrade to another major version."`
	UpgradedTo    string     `json:"upgradedTo,omitempty" doc:"That version." example:"19"`
	Version       string     `json:"version"`
	DeletedAt     time.Time  `json:"deletedAt" doc:"When it was deleted or upgraded."`
	ExpiresAt     time.Time  `json:"expiresAt" doc:"When its backups go. Until then it can be restored."`
	EarliestPoint *time.Time `json:"earliestPoint,omitempty"`
	LatestPoint   *time.Time `json:"latestPoint,omitempty"`
}

// retried does something again that failed because the controller wrote at the same moment, as
// it does whenever it has something new to say about a database.
func (s *server) retried(do func() error) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		err := do()
		// The admission check's refusal while an operation runs is a conflict too, and does not
		// pass that quickly.
		if status := apierrors.APIStatus(nil); errors.As(err, &status) && deniedBy.MatchString(status.Status().Message) {
			return s.translate(err)
		}
		return err
	})
}

func mayView(who identity.Principal, p *v1alpha1.Project, db *v1alpha1.Database) bool {
	return who.May(identity.View, identity.Target{Project: p.Name, Groups: p.Spec.Groups, Database: db.Name})
}

func (s *server) answer(ctx context.Context, in string, db *v1alpha1.Database) (*body[Database], error) {
	var p v1alpha1.Project
	if err := s.Client.Get(ctx, client.ObjectKey{Name: in}, &p); err != nil {
		return nil, err
	}
	return &body[Database]{databaseOf(caller(ctx), &p, db)}, nil
}

// database is what it asks for. Backups are kept for retention days when it does not say.
func (n NewDatabase) database(by identity.Person, retention int32) (*v1alpha1.Database, error) {
	storage, err := amount("storage", n.Storage)
	if err != nil {
		return nil, err
	}
	if storage == nil {
		return nil, badField("storage", "storage is needed; give an amount such as 10Gi")
	}
	limit, err := amount("storageGrowthLimit", n.StorageGrowthLimit)
	if err != nil {
		return nil, err
	}
	db := &v1alpha1.Database{
		ObjectMeta: metav1.ObjectMeta{Name: n.Name, Annotations: map[string]string{AnnotationCreatedBy: by.ID, AnnotationCreatedByName: by.Name}},
		Spec: v1alpha1.DatabaseSpec{Engine: v1alpha1.EnginePostgres, Flavor: n.Flavor, Preset: n.Preset, Storage: *storage, StorageGrowthLimit: limit, Shape: n.Shape, ReadReplicas: n.ReadReplicas,
			State: v1alpha1.StateRunning, DeletionProtection: n.DeletionProtection, Backup: v1alpha1.BackupPolicy{RetentionDays: retention}, MaintenanceWindow: n.MaintenanceWindow.spec(),
			Postgres: &v1alpha1.PostgresSpec{Version: n.Postgres.Version, Extensions: n.Postgres.Extensions, Parameters: n.Postgres.Parameters}},
	}
	if n.Backup != nil {
		db.Spec.Backup.RetentionDays = n.Backup.RetentionDays
	}
	if n.Exposure != nil {
		db.Spec.Exposure = v1alpha1.Exposure{External: n.Exposure.External, AllowedAddresses: n.Exposure.AllowedAddresses}
	}
	return db, nil
}

// usualRetention is how many days backups are kept when nobody says: 7, or fewer where the
// administrator allows no more.
func (s *server) usualRetention(ctx context.Context) (int32, error) {
	limits, err := s.limits(ctx)
	if err != nil {
		return 0, err
	}
	return min(7, *limits.Status.InForce.MaxRetentionDays), nil
}

func set[T any](to *T, value *T) {
	if value != nil {
		*to = *value
	}
}

func (c DatabaseChange) apply(spec *v1alpha1.DatabaseSpec) error {
	set(&spec.Preset, c.Preset)
	set(&spec.Shape, c.Shape)
	set(&spec.ReadReplicas, c.ReadReplicas)
	set(&spec.State, c.State)
	if c.Storage != nil {
		storage, err := amount("storage", *c.Storage)
		if err != nil {
			return err
		}
		set(&spec.Storage, storage)
	}
	if c.StorageGrowthLimit != nil {
		limit, err := amount("storageGrowthLimit", *c.StorageGrowthLimit)
		if err != nil {
			return err
		}
		spec.StorageGrowthLimit = limit
	}
	if c.DeletionProtection != nil {
		spec.DeletionProtection = c.DeletionProtection
	}
	if c.Backup != nil {
		spec.Backup.RetentionDays = c.Backup.RetentionDays
	}
	if c.MaintenanceWindow != nil {
		spec.MaintenanceWindow = c.MaintenanceWindow.spec()
	}
	if c.Exposure != nil {
		spec.Exposure = v1alpha1.Exposure{External: c.Exposure.External, AllowedAddresses: c.Exposure.AllowedAddresses}
	}
	if c.SQLWriters != nil {
		writers := make([]string, 0, len(*c.SQLWriters))
		for _, email := range *c.SQLWriters {
			email = strings.ToLower(strings.TrimSpace(email))
			if at := strings.Index(email, "@"); at < 1 || at == len(email)-1 || strings.ContainsAny(email, " \t\n,;") || len(email) > 254 {
				return badField("sqlWriters", "%q is not an email address; give addresses such as ada@example.com", email)
			}
			if !slices.Contains(writers, email) {
				writers = append(writers, email)
			}
		}
		if len(writers) > 50 {
			return badField("sqlWriters", "%d people were given, and there can be 50 at most; for more, make them owners of the project", len(writers))
		}
		spec.SQLWriters = writers
	}
	if c.Postgres != nil && spec.Postgres != nil {
		set(&spec.Postgres.Extensions, c.Postgres.Extensions)
		set(&spec.Postgres.Parameters, c.Postgres.Parameters)
	}
	return nil
}
