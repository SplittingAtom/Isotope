package controller

import (
	"context"
	"log/slog"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/identity"
)

// firstProject gives an installation without any project one that the groups Catalyst seeds
// can use at once (R-GOV-2). The controller does it and not the chart, so that an upgrade
// never puts back what a project's owners changed.
type firstProject struct {
	client client.Client
	live   client.Reader
	name   string
	log    *slog.Logger
}

// NeedLeaderElection has only the acting replica do it.
func (*firstProject) NeedLeaderElection() bool { return true }

// Start tries until it is known that there is a project.
func (f *firstProject) Start(ctx context.Context) error {
	for {
		err := f.ensure(ctx)
		if err == nil {
			return nil
		}
		f.log.WarnContext(ctx, "the first project could not be created yet", "error", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(recheck):
		}
	}
}

func (f *firstProject) ensure(ctx context.Context) error {
	var projects v1alpha1.ProjectList
	if err := f.live.List(ctx, &projects, client.Limit(1)); err != nil || len(projects.Items) > 0 {
		return err
	}
	err := f.client.Create(ctx, &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: f.name}, Spec: v1alpha1.ProjectSpec{Groups: v1alpha1.GroupBindings{
		Owners:  []string{identity.SeededOwnersGroup},
		Members: []string{identity.SeededMembersGroup},
		Viewers: []string{identity.SeededViewersGroup},
	}}})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}
