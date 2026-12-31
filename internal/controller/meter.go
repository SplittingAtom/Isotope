package controller

import (
	"context"
	"log/slog"
	"maps"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/objectstore"
	"github.com/splittingatom/isotope/internal/project"
)

const (
	// meterEvery is how often what is in use is looked at. What comes and goes in between is not
	// in the peaks.
	meterEvery = time.Minute
	// weighEvery is how often the backups of a project are added up, which lists every object of it.
	weighEvery = time.Hour
)

// meter records what the usage page shows (R-UI-5, R-GOV-5).
type meter struct {
	client  client.Client
	history History
	stores  stores
	log     *slog.Logger
	// weighed is when each project was last looked at in the store it has.
	weighed map[inStore]time.Time
}

type inStore struct{ project, store string }

// NeedLeaderElection has only the acting replica do it.
func (*meter) NeedLeaderElection() bool { return true }

// Start runs until ctx ends.
func (m *meter) Start(ctx context.Context) error {
	for {
		if err := m.count(ctx); err != nil && ctx.Err() == nil {
			m.log.WarnContext(ctx, "what is in use could not be recorded; it is tried again in a minute", "error", err)
		}
		if err := m.weigh(ctx); err != nil && ctx.Err() == nil {
			m.log.WarnContext(ctx, "the storage of the backups could not be recorded; it is tried again in a minute", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(meterEvery):
		}
	}
}

func (m *meter) count(ctx context.Context) error {
	use, err := project.UsedByAll(ctx, m.client)
	if err != nil {
		return err
	}
	return m.history.SaveUsage(ctx, time.Now(), use.Usage())
}

// weigh adds up the backups of each project whose hour has passed, or that has a store it was not
// looked at in yet. Those of deleted databases count too. A store that does not answer leaves the
// last figure of its projects.
func (m *meter) weigh(ctx context.Context) error {
	var projects v1alpha1.ProjectList
	if err := m.client.List(ctx, &projects); err != nil {
		return err
	}
	if m.weighed == nil {
		m.weighed = map[inStore]time.Time{}
	}
	names, there := []string{}, map[inStore]bool{}
	for i := range projects.Items {
		p := &projects.Items[i]
		if p.Spec.ObjectStore == "" {
			continue
		}
		names = append(names, p.Name)
		at := inStore{p.Name, p.Spec.ObjectStore}
		there[at] = true
		if last, ok := m.weighed[at]; ok && time.Since(last) < weighEvery {
			continue
		}
		store, missing, err := m.stores.of(ctx, project.Namespace(p.Name))
		if err != nil {
			return err
		}
		if missing != "" {
			continue // The project's status says so.
		}
		bytes, err := weight(ctx, store)
		if err != nil {
			m.weighed[at] = time.Now()
			m.log.WarnContext(ctx, "the backups of a project could not be added up; it is tried again in an hour", "project", p.Name, "error", err)
			continue
		}
		if err := m.history.SaveBackupStorage(ctx, history.BackupStorage{Project: p.Name, Bytes: bytes, MeasuredAt: time.Now()}); err != nil {
			return err
		}
		m.weighed[at] = time.Now()
	}
	maps.DeleteFunc(m.weighed, func(at inStore, _ time.Time) bool { return !there[at] })
	return m.history.KeepBackupStorage(ctx, names)
}

func weight(ctx context.Context, store engine.Store) (bytes int64, err error) {
	objects, err := store.Contents.List(ctx, objectstore.Path(store.Spec.Prefix, store.Project)+"/")
	for _, o := range objects {
		bytes += o.Size
	}
	return bytes, err
}
