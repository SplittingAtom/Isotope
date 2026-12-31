package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// OperationType says what an operation does. Types can be added.
type OperationType string

// The operation types.
const (
	OperationCreate       OperationType = "create"
	OperationUpdate       OperationType = "update"
	OperationResize       OperationType = "resize"
	OperationStop         OperationType = "stop"
	OperationStart        OperationType = "start"
	OperationDelete       OperationType = "delete"
	OperationBackup       OperationType = "backup"
	OperationRestore      OperationType = "restore"
	OperationMinorUpgrade OperationType = "minor-upgrade"
	OperationMajorUpgrade OperationType = "major-upgrade"
	// OperationUpgradeRehearsal upgrades a copy, and leaves the database itself alone.
	OperationUpgradeRehearsal OperationType = "upgrade-rehearsal"
	OperationIssueCredential  OperationType = "issue-credential"  //nolint:gosec // The name of an operation, not a credential.
	OperationRotateCredential OperationType = "rotate-credential" //nolint:gosec // The name of an operation, not a credential.
	OperationSuperuser        OperationType = "superuser"         // Somebody got a superuser credential.
	OperationSuperuserEnd     OperationType = "superuser-end"     // It ended.
	OperationRevokeCredential OperationType = "revoke-credential" //nolint:gosec // The name of an operation, not a credential.
)

// OperationPhase is where an operation is. The schema does not list the phases, and a client
// must accept one it does not know, so that a held phase can be added for approvals.
type OperationPhase string

// The phases of version 1.
const (
	OperationPending   OperationPhase = "Pending"
	OperationRunning   OperationPhase = "Running"
	OperationSucceeded OperationPhase = "Succeeded"
	OperationFailed    OperationPhase = "Failed"
)

// Operation is one tracked action on a database. It is short-lived: a finished one is copied
// to the history database and removed.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=isoop,categories=isotope
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Database",type=string,JSONPath=`.spec.database`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Requester",type=string,JSONPath=`.spec.requester.name`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Operation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec OperationSpec `json:"spec"`
	// +optional
	Status OperationStatus `json:"status,omitempty"`
}

// OperationSpec says what is done, to which database and for whom.
//
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="an operation cannot change once it is recorded"
type OperationSpec struct {
	// +kubebuilder:validation:MinLength=1
	Database string `json:"database"`
	// +kubebuilder:validation:MinLength=1
	Type OperationType `json:"type"`
	// Requester is the person, or Isotope itself for scheduled work.
	Requester Requester `json:"requester"`
}

// Requester is who an operation is for.
type Requester struct {
	// Kind is "person", "system" for scheduled work, or "administrator" for a resource that
	// was applied directly.
	// +kubebuilder:validation:Enum=person;system;administrator
	Kind string `json:"kind"`
	// ID is the person's id in Catalyst.
	// +optional
	ID string `json:"id,omitempty"`
	// Name to show.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Agent that acted for the person, when one did.
	// +optional
	Agent string `json:"agent,omitempty"`
}

// OperationStatus is the observed state of an Operation. Its phase is its own, so it does
// not use Status.
type OperationStatus struct {
	// +optional
	Phase OperationPhase `json:"phase,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// LastOperation is this operation, as the resource it changes shows it.
	// +optional
	LastOperation *LastOperation `json:"lastOperation,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Steps in the order they run.
	// +listType=map
	// +listMapKey=name
	// +optional
	Steps []OperationStep `json:"steps,omitempty"`
	// Message says how it ended, for a person.
	// +optional
	Message string `json:"message,omitempty"`
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`
}

// OperationStep is one step of an operation.
type OperationStep struct {
	Name  string         `json:"name"`
	Phase OperationPhase `json:"phase"`
	// +optional
	Message string `json:"message,omitempty"`
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`
}

// OperationList is a list of operations.
//
// +kubebuilder:object:root=true
type OperationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Operation `json:"items"`
}
