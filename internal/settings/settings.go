// Package settings finds the limits in force: what the administrator set, and for the rest what
// Isotope was installed with.
package settings

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/project"
)

// Installed are the limits of an installation that says nothing else.
func Installed() v1alpha1.PlatformSettingsSpec {
	n := func(n int32) *int32 { return &n }
	return v1alpha1.PlatformSettingsSpec{MaxRetentionDays: n(35), MaxUpgradeDeferralDays: n(28), CredentialHours: n(8), MaxCredentialHours: n(7 * 24), KeepAuditDays: n(730), KeepOperationsDays: n(365), KeepStatementsDays: n(90), SQLMaxRows: n(1000), SQLTimeoutSeconds: n(30)}
}

// Fill takes what is left out from the defaults.
func Fill(set, defaults v1alpha1.PlatformSettingsSpec) v1alpha1.PlatformSettingsSpec {
	set.DefaultQuota = project.Effective(set.DefaultQuota, defaults.DefaultQuota)
	for _, limit := range []struct {
		to   **int32
		from *int32
	}{
		{&set.MaxRetentionDays, defaults.MaxRetentionDays},
		{&set.MaxUpgradeDeferralDays, defaults.MaxUpgradeDeferralDays},
		{&set.CredentialHours, defaults.CredentialHours},
		{&set.MaxCredentialHours, defaults.MaxCredentialHours},
		{&set.KeepAuditDays, defaults.KeepAuditDays},
		{&set.KeepOperationsDays, defaults.KeepOperationsDays},
		{&set.KeepStatementsDays, defaults.KeepStatementsDays},
		{&set.SQLMaxRows, defaults.SQLMaxRows},
		{&set.SQLTimeoutSeconds, defaults.SQLTimeoutSeconds},
	} {
		if *limit.to == nil && limit.from != nil {
			value := *limit.from
			*limit.to = &value
		}
	}
	return set
}

// Source reads the limits in force.
type Source struct {
	Reader   client.Reader
	Defaults v1alpha1.PlatformSettingsSpec
}

// Get returns every limit.
func (s Source) Get(ctx context.Context) (v1alpha1.PlatformSettingsSpec, error) {
	var found v1alpha1.PlatformSettings
	if err := s.Reader.Get(ctx, client.ObjectKey{Name: v1alpha1.SettingsName}, &found); client.IgnoreNotFound(err) != nil {
		return v1alpha1.PlatformSettingsSpec{}, err
	}
	return Fill(found.Spec, s.Defaults), nil
}
