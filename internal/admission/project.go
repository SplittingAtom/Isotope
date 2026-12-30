// Package admission is the check that every write to an Isotope resource passes, whoever makes
// it.
package admission

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/project"
)

// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-project,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=projects,verbs=delete,versions=v1alpha1,name=project.isotope.splittingatom.io,admissionReviewVersions=v1

// Project checks writes to projects.
type Project struct {
	// Reader without a cache.
	Reader client.Reader
}

var _ admission.Validator[*v1alpha1.Project] = Project{}

// ValidateCreate accepts all: the resource definition checks what there is to check.
func (Project) ValidateCreate(context.Context, *v1alpha1.Project) (admission.Warnings, error) {
	return nil, nil
}

// ValidateUpdate accepts all, as ValidateCreate does.
func (Project) ValidateUpdate(context.Context, *v1alpha1.Project, *v1alpha1.Project) (admission.Warnings, error) {
	return nil, nil
}

// ValidateDelete refuses while the project has databases or retained backups (R-LIFE-5).
func (v Project) ValidateDelete(ctx context.Context, p *v1alpha1.Project) (admission.Warnings, error) {
	remaining, err := project.Remaining(ctx, v.Reader, p)
	if err != nil {
		return nil, fmt.Errorf("project %q was not deleted, because what it still has could not be checked: %w", p.Name, err)
	}
	if remaining != "" {
		return nil, fmt.Errorf("project %q still has %s; a project can be deleted when it has no databases and no retained backups", p.Name, remaining)
	}
	return nil, nil
}
