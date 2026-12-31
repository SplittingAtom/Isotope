package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// DeletedDatabase is what stays of a database that was deleted, or of how it was before a major
// upgrade: its settings, and where its backups are. The controller makes it, under the name of the database, which nothing else can
// have meanwhile. When it goes, at its time or before, the backups go too, except named ones.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=isodel,categories=isotope
// +kubebuilder:printcolumn:name="Deleted",type=date,JSONPath=`.spec.deletedAt`
// +kubebuilder:printcolumn:name="Expires",type=string,JSONPath=`.spec.expiresAt`
type DeletedDatabase struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec DeletedDatabaseSpec `json:"spec"`
	// +optional
	Status DeletedDatabaseStatus `json:"status,omitempty"`
}

// DeletedDatabaseSpec is all that a restore needs.
//
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="what is known of a deleted database cannot change"
type DeletedDatabaseSpec struct {
	// Name the database has, when this is not a deleted one, but one as it was before an upgrade to
	// another major version. The database itself is still there.
	// +optional
	Name string `json:"name,omitempty"`
	// UpgradedTo is that version, such as "19".
	// +optional
	UpgradedTo string `json:"upgradedTo,omitempty"`
	// UID the database had.
	UID types.UID `json:"uid"`
	// Database has the settings it had.
	Database DatabaseSpec `json:"database"`
	// Version it ran, such as "18.4".
	Version string `json:"version"`
	// Path is the folder in the project's object store that holds the backups.
	Path string `json:"path"`
	// EarliestPoint and LatestPoint are the times it can be restored to.
	// +optional
	EarliestPoint *metav1.Time `json:"earliestPoint,omitempty"`
	// +optional
	LatestPoint *metav1.Time `json:"latestPoint,omitempty"`
	DeletedAt   metav1.Time  `json:"deletedAt"`
	// ExpiresAt is when the backups go, and the name is free again.
	ExpiresAt metav1.Time `json:"expiresAt"`
}

// DeletedDatabaseStatus is the observed state of a DeletedDatabase.
type DeletedDatabaseStatus struct {
	Status `json:",inline"`
}

// DeletedDatabaseList is a list of deleted databases.
//
// +kubebuilder:object:root=true
type DeletedDatabaseList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DeletedDatabase `json:"items"`
}
