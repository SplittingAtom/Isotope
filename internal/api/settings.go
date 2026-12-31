package api

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/settings"
)

// Limits apply to the whole installation.
type Limits struct {
	DefaultQuota           Quota  `json:"defaultQuota,omitempty" doc:"Limits of a project that has none of its own."`
	MaxRetentionDays       *int32 `json:"maxRetentionDays,omitempty" minimum:"1" maximum:"3650" doc:"The most days that a database's backups can be kept."`
	MaxUpgradeDeferralDays *int32 `json:"maxUpgradeDeferralDays,omitempty" minimum:"0" maximum:"365" doc:"The most days that a minor upgrade can be put off."`
	CredentialHours        *int32 `json:"credentialHours,omitempty" minimum:"1" maximum:"8760" doc:"How long a person's credential lasts when they do not say."`
	MaxCredentialHours     *int32 `json:"maxCredentialHours,omitempty" minimum:"1" maximum:"8760" doc:"The longest that a person's credential can last."`
	KeepAuditDays          *int32 `json:"keepAuditDays,omitempty" minimum:"1" maximum:"36500" doc:"How long audit entries are kept. Older ones are removed within the hour."`
	KeepOperationsDays     *int32 `json:"keepOperationsDays,omitempty" minimum:"1" maximum:"36500" doc:"How long finished operations are kept. Older ones are removed within the hour."`
	KeepStatementsDays     *int32 `json:"keepStatementsDays,omitempty" minimum:"1" maximum:"36500" doc:"How long the record of SQL that people and agents ran is kept. Older statements are removed within the hour."`
	SQLMaxRows             *int32 `json:"sqlMaxRows,omitempty" minimum:"1" maximum:"10000" doc:"The most rows that a statement of SQL returns."`
	SQLTimeoutSeconds      *int32 `json:"sqlTimeoutSeconds,omitempty" minimum:"1" maximum:"300" doc:"How long a statement of SQL may take."`
}

// Settings are the limits of the installation.
type Settings struct {
	Own     Limits `json:"own" doc:"What a platform administrator set. The rest is as Isotope was installed with."`
	InForce Limits `json:"inForce" doc:"Every limit, with the rest filled in."`
	Status  Status `json:"status"`
}

func limitsOf(s v1alpha1.PlatformSettingsSpec) Limits {
	return Limits{quotaOf(s.DefaultQuota), s.MaxRetentionDays, s.MaxUpgradeDeferralDays, s.CredentialHours, s.MaxCredentialHours, s.KeepAuditDays, s.KeepOperationsDays, s.KeepStatementsDays, s.SQLMaxRows, s.SQLTimeoutSeconds}
}

// detail says which limits there are, for the audit trail.
func (l Limits) detail() string {
	var said []string
	for _, limit := range []struct {
		name  string
		value *int32
	}{
		{"maxRetentionDays", l.MaxRetentionDays},
		{"maxUpgradeDeferralDays", l.MaxUpgradeDeferralDays},
		{"credentialHours", l.CredentialHours},
		{"maxCredentialHours", l.MaxCredentialHours},
		{"keepAuditDays", l.KeepAuditDays},
		{"keepOperationsDays", l.KeepOperationsDays},
		{"keepStatementsDays", l.KeepStatementsDays},
		{"sqlMaxRows", l.SQLMaxRows},
		{"sqlTimeoutSeconds", l.SQLTimeoutSeconds},
	} {
		if limit.value != nil {
			said = append(said, fmt.Sprintf("%s: %d", limit.name, *limit.value))
		}
	}
	if l.DefaultQuota != (Quota{}) {
		said = append(said, projectDetail(nil, nil, &l.DefaultQuota, nil))
	}
	return cmp.Or(strings.Join(said, "; "), "every limit as installed")
}

func settingsOf(s *v1alpha1.PlatformSettings) *body[Settings] {
	return &body[Settings]{Settings{limitsOf(s.Spec), limitsOf(s.Status.InForce), statusOf(s, s.Status.Status)}}
}

func (s *server) limits(ctx context.Context) (*v1alpha1.PlatformSettings, error) {
	found := &v1alpha1.PlatformSettings{ObjectMeta: metav1.ObjectMeta{Name: v1alpha1.SettingsName}}
	if err := s.Client.Get(ctx, client.ObjectKeyFromObject(found), found); client.IgnoreNotFound(err) != nil {
		return nil, err
	}
	found.Status.InForce = settings.Fill(found.Status.InForce, settings.Installed()) // A new installation has none yet.
	return found, nil
}

func (s *server) settings(api huma.API) {
	add(api, s, "platform", "get-settings", http.MethodGet, "/settings", "The limits of the installation", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[Settings], error) {
			found, err := s.limits(ctx)
			if err != nil {
				return nil, err
			}
			return settingsOf(found), nil
		})
	add(api, s, "platform", "put-settings", http.MethodPut, "/settings", "Set the limits of the installation, as a platform administrator. One left out is as Isotope was installed with", http.StatusOK,
		func(ctx context.Context, in *struct{ Body Limits }) (*body[Settings], error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			note(ctx, func(e *history.Entry) { e.Detail = in.Body.detail() })
			quota, err := in.Body.DefaultQuota.spec("defaultQuota")
			if err != nil {
				return nil, err
			}
			b, changed := in.Body, &v1alpha1.PlatformSettings{ObjectMeta: metav1.ObjectMeta{Name: v1alpha1.SettingsName}}
			if err := s.put(ctx, changed, func() {
				changed.Spec = v1alpha1.PlatformSettingsSpec{DefaultQuota: quota, MaxRetentionDays: b.MaxRetentionDays, MaxUpgradeDeferralDays: b.MaxUpgradeDeferralDays,
					CredentialHours: b.CredentialHours, MaxCredentialHours: b.MaxCredentialHours, KeepAuditDays: b.KeepAuditDays, KeepOperationsDays: b.KeepOperationsDays,
					KeepStatementsDays: b.KeepStatementsDays, SQLMaxRows: b.SQLMaxRows, SQLTimeoutSeconds: b.SQLTimeoutSeconds}
			}); err != nil {
				return nil, err
			}
			return settingsOf(changed), nil
		})
}
