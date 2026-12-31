package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// SettingsName is the name of the one PlatformSettings there is.
const SettingsName = "default"

// PlatformSettings are the limits that the platform administrator sets for the whole
// installation. There is one, named default.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=platformsettings,singular=platformsettings,scope=Cluster,categories=isotope
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'default'",message="there is one PlatformSettings, and its name is default"
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type PlatformSettings struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +optional
	Spec PlatformSettingsSpec `json:"spec,omitempty"`
	// +optional
	Status PlatformSettingsStatus `json:"status,omitempty"`
}

// PlatformSettingsSpec holds the limits. One that is left out is as Isotope was installed with.
type PlatformSettingsSpec struct {
	// DefaultQuota applies where a project sets no limit.
	// +optional
	DefaultQuota Quota `json:"defaultQuota,omitempty"`
	// MaxRetentionDays is the most a database's backups are kept.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=3650
	// +optional
	MaxRetentionDays *int32 `json:"maxRetentionDays,omitempty"`
	// MaxUpgradeDeferralDays is the longest a minor upgrade can be put off.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=365
	// +optional
	MaxUpgradeDeferralDays *int32 `json:"maxUpgradeDeferralDays,omitempty"`
	// CredentialHours is how long a person's credential lasts when they do not say.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=8760
	// +optional
	CredentialHours *int32 `json:"credentialHours,omitempty"`
	// MaxCredentialHours is the longest a person's credential can last.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=8760
	// +optional
	MaxCredentialHours *int32 `json:"maxCredentialHours,omitempty"`
	// KeepAuditDays is how long audit entries are kept.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=36500
	// +optional
	KeepAuditDays *int32 `json:"keepAuditDays,omitempty"`
	// KeepOperationsDays is how long finished operations are kept.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=36500
	// +optional
	KeepOperationsDays *int32 `json:"keepOperationsDays,omitempty"`
	// KeepStatementsDays is how long the record of SQL that people and agents ran is kept.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=36500
	// +optional
	KeepStatementsDays *int32 `json:"keepStatementsDays,omitempty"`
	// SQLMaxRows is the most rows that a statement run through Isotope returns.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10000
	// +optional
	SQLMaxRows *int32 `json:"sqlMaxRows,omitempty"`
	// SQLTimeoutSeconds is how long such a statement may take.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=300
	// +optional
	SQLTimeoutSeconds *int32 `json:"sqlTimeoutSeconds,omitempty"`
}

// PlatformSettingsStatus is the observed state of PlatformSettings.
type PlatformSettingsStatus struct {
	Status `json:",inline"`
	// InForce has every limit, with those of the installation filled in.
	// +optional
	InForce PlatformSettingsSpec `json:"inForce,omitempty"`
}

// PlatformSettingsList is a list of settings.
//
// +kubebuilder:object:root=true
type PlatformSettingsList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PlatformSettings `json:"items"`
}
