package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Backup is a named backup on demand. It is kept until it is deleted, whatever the
// database's retention.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=isobak,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Database",type=string,JSONPath=`.spec.database`
// +kubebuilder:printcolumn:name="Size",type=string,JSONPath=`.status.size`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Backup struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec BackupSpec `json:"spec"`
	// +optional
	Status BackupStatus `json:"status,omitempty"`
}

// BackupSpec names the database to back up.
//
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="a backup cannot change; take another"
type BackupSpec struct {
	// Database in the same project.
	// +kubebuilder:validation:MinLength=1
	Database string `json:"database"`
}

// BackupStatus is the observed state of a Backup.
type BackupStatus struct {
	Status `json:",inline"`
	// Version of the engine the backup was taken from, such as "18.4".
	// +optional
	Version string `json:"version,omitempty"`
	// +optional
	Size *resource.Quantity `json:"size,omitempty"`
	// Engine that took the backup.
	// +optional
	Engine EngineName `json:"engine,omitempty"`
	// Path is the folder in the object store that holds the backup and the logs it needs, and
	// ID the engine's own name for the backup in there. A restore needs both, also after the
	// database is gone.
	// +optional
	Path string `json:"path,omitempty"`
	// +optional
	ID string `json:"id,omitempty"`
	// Settings the database had. A restore of the backup makes one with the same.
	// +optional
	Settings *DatabaseSpec `json:"settings,omitempty"`
	// CompletedAt is the time a restore of this backup returns to.
	// +optional
	CompletedAt *metav1.Time `json:"completedAt,omitempty"`
}

// BackupList is a list of backups.
//
// +kubebuilder:object:root=true
type BackupList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Backup `json:"items"`
}

// Restore creates a new database from a backup or a point in time. The source is untouched.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=isorest,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="From",type=string,JSONPath=`.spec.source.database`
// +kubebuilder:printcolumn:name="To",type=string,JSONPath=`.spec.target.name`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Restore struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec RestoreSpec `json:"spec"`
	// +optional
	Status RestoreStatus `json:"status,omitempty"`
}

// RestoreSpec says what to restore, and into what.
//
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="a restore cannot change; start another"
type RestoreSpec struct {
	Source RestoreSource `json:"source"`
	Target RestoreTarget `json:"target"`
}

// RestoreSource is a backup, a point in time, or, with neither, the latest point.
//
// +kubebuilder:validation:XValidation:rule="!(has(self.backup) && has(self.pointInTime))",message="set backup or pointInTime, not both; with neither, the latest point is restored"
type RestoreSource struct {
	// Database the backups are of. It may have been deleted.
	// +kubebuilder:validation:MinLength=1
	Database string `json:"database"`
	// Backup names a Backup.
	// +kubebuilder:validation:MinLength=1
	// +optional
	Backup string `json:"backup,omitempty"`
	// +optional
	PointInTime *metav1.Time `json:"pointInTime,omitempty"`
}

// RestoreTarget is the new database. What is left out is as in the source.
type RestoreTarget struct {
	// Name of the new database.
	// +kubebuilder:validation:MaxLength=40
	// +kubebuilder:validation:Pattern=`^[a-z]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
	// +optional
	Preset string `json:"preset,omitempty"`
	// +kubebuilder:validation:Enum=single;highly-available
	// +optional
	Shape string `json:"shape,omitempty"`
	// +optional
	Storage *resource.Quantity `json:"storage,omitempty"`
}

// RestoreStatus is the observed state of a Restore.
type RestoreStatus struct {
	Status `json:",inline"`
	// RestoredTo is the point the new database starts from.
	// +optional
	RestoredTo *metav1.Time `json:"restoredTo,omitempty"`
}

// RestoreList is a list of restores.
//
// +kubebuilder:object:root=true
type RestoreList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Restore `json:"items"`
}
