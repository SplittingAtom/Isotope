package api

import (
	"context"
	"net/http"
	"slices"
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

// MajorUpgrade is an upgrade to another major version that a database had, or is having.
type MajorUpgrade struct {
	From      string     `json:"from" doc:"The version before." example:"18.7"`
	To        string     `json:"to" example:"19"`
	StoppedAt *time.Time `json:"stoppedAt,omitempty" doc:"When it stopped serving."`
	ServingAt *time.Time `json:"servingAt,omitempty" doc:"When it served again."`
	Failure   string     `json:"failure,omitempty" doc:"Why it failed, when it did. The database runs the version it had, with its data as it was."`
}

func majorUpgradeOf(u *v1alpha1.MajorUpgradeStatus) *MajorUpgrade {
	if u == nil {
		return nil
	}
	return &MajorUpgrade{u.From, u.To, timeOf(u.StoppedAt), timeOf(u.ServingAt), u.Failure}
}

// NewMajorUpgrade says where to.
type NewMajorUpgrade struct {
	Version string `json:"version" pattern:"^[1-9][0-9]$" patternDescription:"a major version, such as 19" doc:"The major version to upgrade to." example:"19"`
}

// NewUpgradeCheck asks whether an upgrade could be made.
type NewUpgradeCheck struct {
	NewMajorUpgrade
	Rehearse bool `json:"rehearse,omitempty" doc:"Upgrade a copy of the database too, made from its backups and removed afterwards. The copy counts against the quota while it is there."`
}

// UpgradeCheck says whether a database could be upgraded.
type UpgradeCheck struct {
	ID        string            `json:"id"`
	Database  string            `json:"database"`
	From      string            `json:"from,omitempty" doc:"The version it runs."`
	To        string            `json:"to"`
	Rehearse  bool              `json:"rehearse"`
	Blockers  []string          `json:"blockers" doc:"What has to be put right first. Nothing was changed."`
	Rehearsal *Rehearsal        `json:"rehearsal,omitempty"`
	CreatedAt time.Time         `json:"createdAt"`
	Status    Status            `json:"status" doc:"Ready when nothing stands in the way, and Failed when something does."`
	Operation *OperationSummary `json:"operation,omitempty" doc:"Of a rehearsal."`
}

// Rehearsal is how the upgrade of the copy went.
type Rehearsal struct {
	Outcome       string `json:"outcome,omitempty" doc:"Succeeded or Failed, once it is known."`
	Message       string `json:"message,omitempty" doc:"Why it failed."`
	OutageSeconds int64  `json:"outageSeconds,omitempty" doc:"How long the copy did not serve. The database will take about as long."`
}

// OnUpgradeCheck names a check.
type OnUpgradeCheck struct {
	OnDatabase
	Check string `path:"check" doc:"The id of the check."`
}

func upgradeCheckOf(u *v1alpha1.UpgradeCheck) UpgradeCheck {
	out := UpgradeCheck{ID: u.Name, Database: u.Spec.Database, From: u.Status.From, To: u.Spec.Version, Rehearse: u.Spec.Rehearse, Blockers: u.Status.Blockers,
		CreatedAt: u.CreationTimestamp.UTC(), Status: statusOf(u, u.Status.Status)}
	if out.Blockers == nil {
		out.Blockers = []string{}
	}
	if r := u.Status.Rehearsal; r != nil {
		out.Rehearsal = &Rehearsal{string(r.Outcome), r.Message, r.OutageSeconds}
	}
	if last := u.Status.LastOperation; last != nil {
		out.Operation = summaryOf(last)
	} else if u.Spec.Rehearse {
		out.Operation = pending(operation.Request{Type: v1alpha1.OperationUpgradeRehearsal}, operation.Name(u, "rehearsal"))
	}
	return out
}

func (s *server) majorUpgrades(api huma.API) {
	const checks = "/projects/{project}/databases/{database}/upgrade-checks"
	add(api, s, "databases", "check-major-upgrade", http.MethodPost, checks, "See what stands in the way of an upgrade to another major version, and rehearse it on a copy if asked. The database is not changed", http.StatusCreated,
		func(ctx context.Context, in *struct {
			OnDatabase
			Body NewUpgradeCheck
		}) (*body[UpgradeCheck], error) {
			note(ctx, func(e *history.Entry) {
				e.Detail = "check of an upgrade to " + in.Body.Version
				if in.Body.Rehearse {
					e.Detail = "rehearsal of an upgrade to " + in.Body.Version
				}
			})
			db, err := s.database(ctx, in.Project, in.Database, identity.ManageDatabase)
			if err != nil {
				return nil, err
			}
			u := &v1alpha1.UpgradeCheck{ObjectMeta: metav1.ObjectMeta{GenerateName: db.Name + "-", Namespace: db.Namespace,
				OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Database", Name: db.Name, UID: db.UID}}},
				Spec: v1alpha1.UpgradeCheckSpec{Database: db.Name, Version: in.Body.Version, Rehearse: in.Body.Rehearse}}
			operation.StampNew(u, v1alpha1.OperationUpgradeRehearsal, requester(caller(ctx)))
			if err := s.Client.Create(ctx, u); err != nil {
				return nil, err
			}
			if u.Spec.Rehearse {
				note(ctx, func(e *history.Entry) { e.Operation = operation.Name(u, "rehearsal") })
				return &body[UpgradeCheck]{upgradeCheckOf(u)}, nil
			}
			// It takes a moment. After that the answer says so, and it can be asked for again.
			for until := time.Now().Add(15 * time.Second); u.Status.CheckedAt == nil && time.Now().Before(until); {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(300 * time.Millisecond):
				}
				if err := s.Client.Get(ctx, client.ObjectKeyFromObject(u), u); err != nil {
					return nil, err
				}
			}
			return &body[UpgradeCheck]{upgradeCheckOf(u)}, nil
		})
	checksOf := func(ctx context.Context, in OnDatabase) ([]v1alpha1.UpgradeCheck, error) {
		db, err := s.database(ctx, in.Project, in.Database, identity.View)
		if err != nil {
			return nil, err
		}
		var all v1alpha1.UpgradeCheckList
		if err := s.Client.List(ctx, &all, client.InNamespace(project.Namespace(in.Project))); err != nil {
			return nil, err
		}
		of := slices.DeleteFunc(all.Items, func(u v1alpha1.UpgradeCheck) bool { return u.Spec.Database != db.Name })
		slices.SortStableFunc(of, func(a, b v1alpha1.UpgradeCheck) int { return b.CreationTimestamp.Compare(a.CreationTimestamp.Time) })
		return of, nil
	}
	add(api, s, "databases", "list-upgrade-checks", http.MethodGet, checks, "The last check and the last rehearsal of a major upgrade, latest first", http.StatusOK,
		func(ctx context.Context, in *OnDatabase) (*body[list[UpgradeCheck]], error) {
			of, err := checksOf(ctx, *in)
			if err != nil {
				return nil, err
			}
			var out []UpgradeCheck
			for i := range of {
				out = append(out, upgradeCheckOf(&of[i]))
			}
			return listed(out), nil
		})
	add(api, s, "databases", "get-upgrade-check", http.MethodGet, checks+"/{check}", "What a check found, or how far a rehearsal is", http.StatusOK,
		func(ctx context.Context, in *OnUpgradeCheck) (*body[UpgradeCheck], error) {
			of, err := checksOf(ctx, in.OnDatabase)
			if err != nil {
				return nil, err
			}
			for i := range of {
				if of[i].Name == in.Check {
					return &body[UpgradeCheck]{upgradeCheckOf(&of[i])}, nil
				}
			}
			return nil, refuse(http.StatusNotFound, "the database %q has no upgrade check %q; the last check and the last rehearsal are kept", in.Database, in.Check)
		})
	add(api, s, "databases", "upgrade-database", http.MethodPost, "/projects/{project}/databases/{database}/major-upgrade",
		"Upgrade a database to another major version. It is backed up, and then does not serve until the upgrade is over. If that fails, it runs the version it had, with its data as it was. "+
			"There is no way back in place after it succeeded: the database as it was before can be restored as a new one, without what was written since, until those backups expire", http.StatusOK,
		func(ctx context.Context, in *struct {
			OnDatabase
			Body NewMajorUpgrade
		}) (*body[Database], error) {
			return s.alter(ctx, in.OnDatabase, func(db *v1alpha1.Database) error {
				if db.Spec.Postgres == nil {
					return refuse(http.StatusUnprocessableEntity, "the database %q has no major version to upgrade", db.Name)
				}
				if db.Spec.Postgres.Version == in.Body.Version {
					return refuse(http.StatusConflict, "the database %q runs Postgres %s already", db.Name, in.Body.Version)
				}
				db.Spec.Postgres.Version = in.Body.Version
				return nil
			})
		})
}
