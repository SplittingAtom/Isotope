package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Project is a tenant. It creates and owns one namespace, which holds its databases.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=isoproj,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Namespace",type=string,JSONPath=`.status.namespace`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 40 && self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')",message="a project name is at most 40 lowercase letters, digits and dashes, and starts with a letter"
type Project struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ProjectSpec `json:"spec,omitempty"`
	// +optional
	Status ProjectStatus `json:"status,omitempty"`
}

// ProjectSpec is what a platform administrator and the project's owners set.
type ProjectSpec struct {
	// Groups binds Catalyst groups, by name, to roles in this project.
	// +optional
	Groups GroupBindings `json:"groups,omitempty"`
	// Quota limits what the project's databases use together. A limit left out is the
	// installation's default.
	// +optional
	Quota Quota `json:"quota,omitempty"`
	// ObjectStore names the ObjectStore the project's backups go to. A project without one
	// cannot have databases.
	// +optional
	ObjectStore string `json:"objectStore,omitempty"`
	// MaintenanceWindow is the default for the project's databases.
	// +kubebuilder:default={day: "sunday", startUTC: "02:00"}
	// +optional
	MaintenanceWindow *MaintenanceWindow `json:"maintenanceWindow,omitempty"`
}

// GroupBindings says which Catalyst groups hold each role. A person has the highest role
// among their groups.
type GroupBindings struct {
	// +listType=set
	// +kubebuilder:validation:MaxItems=50
	// +optional
	Owners []string `json:"owners,omitempty"`
	// +listType=set
	// +kubebuilder:validation:MaxItems=50
	// +optional
	Members []string `json:"members,omitempty"`
	// +listType=set
	// +kubebuilder:validation:MaxItems=50
	// +optional
	Viewers []string `json:"viewers,omitempty"`
}

// Quota holds the four limits of a project.
type Quota struct {
	// +optional
	CPU *resource.Quantity `json:"cpu,omitempty"`
	// +optional
	Memory *resource.Quantity `json:"memory,omitempty"`
	// +optional
	Storage *resource.Quantity `json:"storage,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	Databases *int32 `json:"databases,omitempty"`
}

// ProjectStatus is the observed state of a Project.
type ProjectStatus struct {
	Status `json:",inline"`
	// Namespace the project owns.
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// Quota in force, with the installation's defaults filled in.
	// +optional
	Quota Quota `json:"quota,omitempty"`
	// Used is what the project's databases count for against the quota.
	// +optional
	Used Quota `json:"used,omitempty"`
	// BackupStorage in use. It is reported and not limited.
	// +optional
	BackupStorage *resource.Quantity `json:"backupStorage,omitempty"`
}

// ProjectList is a list of projects.
//
// +kubebuilder:object:root=true
type ProjectList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Project `json:"items"`
}
