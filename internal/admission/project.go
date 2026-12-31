package admission

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/invalid"
	"github.com/splittingatom/isotope/internal/project"
)

// checkQuota checks the amounts of a quota.
func checkQuota(field string, quota v1alpha1.Quota) error {
	for name, limit := range map[string]*resource.Quantity{"cpu": quota.CPU, "memory": quota.Memory, "storage": quota.Storage} {
		if limit != nil && limit.Sign() < 0 {
			return invalid.At(field+"."+name, "the quota for %s is %s; it cannot be less than 0", name, limit.String())
		}
	}
	return nil
}

func (c *Check) project(ctx context.Context, before, p *v1alpha1.Project) error {
	if err := checkQuota("spec.quota", p.Spec.Quota); err != nil {
		return err
	}
	store := p.Spec.ObjectStore
	if before != nil && before.Spec.ObjectStore == store || before == nil && store == "" {
		return nil
	}
	if before != nil && before.Spec.ObjectStore != "" {
		remaining, err := project.Remaining(ctx, c.Reader, before)
		if err != nil {
			return err
		}
		if remaining != "" {
			return invalid.At("spec.objectStore", "the project's object store cannot change from %q while it has %s, because their backups are there", before.Spec.ObjectStore, remaining)
		}
	}
	if store == "" {
		return nil
	}
	err := c.Reader.Get(ctx, client.ObjectKey{Name: store}, &v1alpha1.ObjectStore{})
	if apierrors.IsNotFound(err) {
		return invalid.At("spec.objectStore", "there is no object store %q; register it first", store)
	}
	return err
}

// deleteProject refuses while the project has databases or retained backups (R-LIFE-5).
func (c *Check) deleteProject(ctx context.Context, p *v1alpha1.Project) error {
	remaining, err := project.Remaining(ctx, c.Reader, p)
	if err != nil {
		return fmt.Errorf("project %q was not deleted, because what it still has could not be checked: %w", p.Name, err)
	}
	if remaining != "" {
		return invalid.At("metadata.name", "project %q still has %s; a project can be deleted when it has no databases and no retained backups", p.Name, remaining)
	}
	return nil
}
