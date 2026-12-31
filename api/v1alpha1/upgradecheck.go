package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// UpgradeCheck says whether a database could be upgraded to another major version. It changes
// nothing in the database. With rehearse, the upgrade is also made on a copy, which is removed
// afterwards. The latest of each kind is kept.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=isocheck,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Database",type=string,JSONPath=`.spec.database`
// +kubebuilder:printcolumn:name="To",type=string,JSONPath=`.spec.version`
// +kubebuilder:printcolumn:name="Rehearse",type=boolean,JSONPath=`.spec.rehearse`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type UpgradeCheck struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec UpgradeCheckSpec `json:"spec"`
	// +optional
	Status UpgradeCheckStatus `json:"status,omitempty"`
}

// UpgradeCheckSpec says what to look at.
//
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="a check cannot change; make another"
type UpgradeCheckSpec struct {
	// Database in the same project.
	// +kubebuilder:validation:MinLength=1
	Database string `json:"database"`
	// Version is the major version to upgrade to, such as "19".
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]$`
	Version string `json:"version"`
	// Rehearse makes the upgrade on a copy of the database, which counts against the project's quota
	// while it is there.
	// +optional
	Rehearse bool `json:"rehearse,omitempty"`
}

// UpgradeCheckStatus is what was found. It is Ready when nothing stands in the way, and Failed
// when something does.
type UpgradeCheckStatus struct {
	Status `json:",inline"`
	// From is the version the database ran, such as "18.7".
	// +optional
	From string `json:"from,omitempty"`
	// Blockers are what has to be put right before the upgrade.
	// +listType=atomic
	// +optional
	Blockers []string `json:"blockers,omitempty"`
	// CheckedAt is when that was looked at.
	// +optional
	CheckedAt *metav1.Time `json:"checkedAt,omitempty"`
	// +optional
	Rehearsal *RehearsalStatus `json:"rehearsal,omitempty"`
}

// RehearsalStatus is how the upgrade of the copy went.
type RehearsalStatus struct {
	// Outcome is Succeeded or Failed, once it is known. The copy can still be there.
	// +optional
	Outcome OperationPhase `json:"outcome,omitempty"`
	// Message says why it failed.
	// +optional
	Message string `json:"message,omitempty"`
	// OutageSeconds is how long the copy did not serve. The database itself will take about as long.
	// +optional
	OutageSeconds int64 `json:"outageSeconds,omitempty"`
}

// UpgradeCheckList is a list of checks.
//
// +kubebuilder:object:root=true
type UpgradeCheckList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []UpgradeCheck `json:"items"`
}
