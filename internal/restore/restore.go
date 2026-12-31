// Package restore works out what a restore makes: a new database, with the settings of its source
// and the place its data comes from. The admission check and the controller agree on it here.
package restore

import (
	"cmp"
	"context"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/invalid"
)

// Plan is what a restore comes to.
type Plan struct {
	// Target is the new database, not created yet.
	Target *v1alpha1.Database
	// Running is the source when it can still write, and its last changes may not be in the
	// backups yet.
	Running *v1alpha1.Database
	// Latest is the last time that is known to be in the backups.
	Latest *metav1.Time
}

// For finds the source and refuses what cannot be restored. The store needs no contents.
func For(ctx context.Context, reader client.Reader, engines engine.Set, store engine.Store, r *v1alpha1.Restore, now time.Time) (*Plan, error) {
	from := r.Spec.Source
	if from.Backup != "" && from.PointInTime != nil {
		return nil, invalid.At("spec.source", "a restore is from a named backup or to a point in time, and not both")
	}
	var plan *Plan
	var err error
	if from.Backup != "" {
		plan, err = ofBackup(ctx, reader, r)
	} else {
		plan, err = ofDatabase(ctx, reader, engines, store, r, now)
	}
	if err != nil {
		return nil, err
	}
	db, wanted := plan.Target, r.Spec.Target
	db.Name, db.Namespace = wanted.Name, r.Namespace
	db.Spec.State = v1alpha1.StateRunning
	// Who may reach the source from outside was not decided for this one.
	db.Spec.Exposure = v1alpha1.Exposure{}
	db.Spec.SQLWriters = nil
	// It starts with what is published now.
	db.Spec.UpgradeNotBefore = nil
	if db.Spec.Postgres != nil {
		db.Spec.Postgres.Release = ""
	}
	if wanted.Preset != "" {
		db.Spec.Preset = wanted.Preset
	}
	if wanted.Shape != "" {
		db.Spec.Shape = wanted.Shape
	}
	if s := wanted.Storage; s != nil {
		if s.Cmp(db.Spec.Storage) < 0 {
			return nil, invalid.At("spec.target.storage", "a restore needs at least the storage of its source: %s was requested, and the source has %s", s.String(), db.Spec.Storage.String())
		}
		db.Spec.Storage = *s
		if limit := db.Spec.StorageGrowthLimit; limit != nil && limit.Cmp(*s) < 0 {
			db.Spec.StorageGrowthLimit = nil
		}
	}
	return plan, nil
}

func ofBackup(ctx context.Context, reader client.Reader, r *v1alpha1.Restore) (*Plan, error) {
	from := r.Spec.Source
	var b v1alpha1.Backup
	err := reader.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: from.Backup}, &b)
	switch {
	case apierrors.IsNotFound(err) || err == nil && b.Spec.Database != from.Database:
		return nil, invalid.At("spec.source.backup", "there is no backup %q of a database %q", from.Backup, from.Database)
	case err != nil:
		return nil, err
	case !b.DeletionTimestamp.IsZero():
		return nil, invalid.At("spec.source.backup", "the backup %q is being deleted", b.Name)
	case b.Status.Phase != v1alpha1.PhaseReady || b.Status.ID == "" || b.Status.Settings == nil:
		return nil, invalid.At("spec.source.backup", "the backup %q is not complete", b.Name)
	}
	db := &v1alpha1.Database{Spec: *b.Status.Settings.DeepCopy()}
	db.Spec.Origin = &v1alpha1.Origin{From: from.Database, Database: v1alpha1.Inside(from.Database, b.Status.Settings), Path: b.Status.Path, BackupID: b.Status.ID}
	return &Plan{Target: db, Latest: b.Status.CompletedAt}, nil
}

func ofDatabase(ctx context.Context, reader client.Reader, engines engine.Set, store engine.Store, r *v1alpha1.Restore, now time.Time) (*Plan, error) {
	from := r.Spec.Source
	key := client.ObjectKey{Namespace: r.Namespace, Name: from.Database}
	var plan Plan
	var settings v1alpha1.DatabaseSpec
	var path string
	var earliest *metav1.Time
	var source v1alpha1.Database
	inside, uid := from.Database, types.UID("")
	err := reader.Get(ctx, key, &source)
	if client.IgnoreNotFound(err) != nil {
		return nil, err
	}
	switch {
	case err == nil && !source.DeletionTimestamp.IsZero():
		return nil, invalid.At("spec.source.database", "the database %q is being deleted; it can be restored when that is finished", from.Database)
	case err == nil:
		e, err := engines.For(&source)
		if err != nil {
			return nil, err
		}
		settings, path, uid = source.Spec, e.BackupPath(&source, store), source.UID
		if points := source.Status.Recovery; points != nil {
			earliest, plan.Latest = points.EarliestPoint, points.LatestPoint
		}
		if source.Spec.State != v1alpha1.StateStopped {
			plan.Running = &source
		}
	default:
		var gone v1alpha1.DeletedDatabase
		if err := reader.Get(ctx, key, &gone); apierrors.IsNotFound(err) || err == nil && !gone.DeletionTimestamp.IsZero() {
			return nil, invalid.At("spec.source.database", "there is no database %q, and no backups of a deleted one", from.Database)
		} else if err != nil {
			return nil, err
		}
		settings, path, earliest, plan.Latest = gone.Spec.Database, gone.Spec.Path, gone.Spec.EarliestPoint, gone.Spec.LatestPoint
		inside, uid = cmp.Or(gone.Spec.Name, from.Database), gone.Spec.UID
	}
	if at := from.PointInTime; at != nil && (earliest == nil || at.Before(earliest)) {
		// Before an upgrade to another major version, its backups went to another folder.
		var records v1alpha1.DeletedDatabaseList
		if err := reader.List(ctx, &records, client.InNamespace(r.Namespace)); err != nil {
			return nil, err
		}
		for _, was := range records.Items {
			s := was.Spec
			if s.UID == uid && s.Name != "" && was.DeletionTimestamp.IsZero() && s.EarliestPoint != nil && s.LatestPoint != nil && !at.Before(s.EarliestPoint) && !at.After(s.LatestPoint.Time) {
				settings, path, earliest, plan.Latest, plan.Running = s.Database, s.Path, s.EarliestPoint, s.LatestPoint, nil
			}
		}
	}
	if earliest == nil {
		return nil, invalid.At("spec.source.database", "the database %q has no complete backup yet", from.Database)
	}
	if at := from.PointInTime; at != nil {
		last := now
		if plan.Running == nil && plan.Latest != nil {
			last = plan.Latest.Time
		}
		if at.Before(earliest) || at.After(last) {
			return nil, invalid.At("spec.source.pointInTime", "the database %q can be restored to a time from %s to %s, and %s was requested; without a time it is restored to its latest state",
				from.Database, earliest.UTC().Format(time.RFC3339), last.UTC().Format(time.RFC3339), at.UTC().Format(time.RFC3339))
		}
	}
	plan.Target = &v1alpha1.Database{Spec: *settings.DeepCopy()}
	plan.Target.Spec.Origin = &v1alpha1.Origin{From: from.Database, Database: v1alpha1.Inside(inside, &settings), Path: path, PointInTime: from.PointInTime}
	return &plan, nil
}
