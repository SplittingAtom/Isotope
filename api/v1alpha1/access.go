package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// Access is what a credential may do in its database.
type Access string

// The access levels.
const (
	AccessReadOnly  Access = "read-only"
	AccessReadWrite Access = "read-write"
	AccessOwner     Access = "owner"
	// AccessSuperuser has no limits inside the database. A person gets it for a short time.
	AccessSuperuser Access = "superuser"
)

// Credential is a role of its own in one database, for one consumer. No password is ever in
// it: an application's goes into a Secret, and a person's is shown once by the API.
//
// MaxSuperuserHours is the longest that somebody can be a superuser (R-CONN-8).
const MaxSuperuserHours = 24

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=isocred,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Database",type=string,JSONPath=`.spec.database`
// +kubebuilder:printcolumn:name="Access",type=string,JSONPath=`.spec.access`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Credential struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec CredentialSpec `json:"spec"`
	// +optional
	Status CredentialStatus `json:"status,omitempty"`
}

// CredentialSpec names the database, the access and the one consumer.
//
// +kubebuilder:validation:XValidation:rule="has(self.application) != has(self.person)",message="a credential is for exactly one consumer: set either application or person"
// +kubebuilder:validation:XValidation:rule="has(self.application) == has(oldSelf.application)",message="the consumer of a credential cannot change; issue another"
// +kubebuilder:validation:XValidation:rule="self.access != 'superuser' || has(self.person)",message="only a person can be a superuser, for a limited time"
type CredentialSpec struct {
	// Database in the same project.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the database of a credential cannot change; issue another"
	Database string `json:"database"`
	// +kubebuilder:validation:Enum=read-only;read-write;owner;superuser
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the access of a credential cannot change; issue another"
	Access Access `json:"access"`
	// Application receives the credential as a Secret in its namespace.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the target of a credential cannot change; issue another"
	// +optional
	Application *ApplicationTarget `json:"application,omitempty"`
	// Person is shown the credential once.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the person and the time limit of a credential cannot change; issue another"
	// +optional
	Person *PersonTarget `json:"person,omitempty"`
	// Rotation is raised by one to have the password replaced.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:XValidation:rule="self >= oldSelf",message="rotation only goes up"
	// +kubebuilder:default=0
	// +optional
	Rotation int64 `json:"rotation"`
}

// ApplicationTarget is where the Secret goes. The namespace must accept credentials.
type ApplicationTarget struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Namespace string `json:"namespace"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	SecretName string `json:"secretName"`
}

// PersonTarget is a person with a time limit. The API issues these, because only its answer can
// give the password.
type PersonTarget struct {
	// UserID is the person's id in Catalyst.
	// +kubebuilder:validation:MinLength=1
	UserID string `json:"userID"`
	// ExpiresAt is when the credential stops working.
	ExpiresAt metav1.Time `json:"expiresAt"`
	// Verifier is what the database keeps instead of the password, which cannot be found from it.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	Verifier string `json:"verifier"`
}

// CredentialStatus is the observed state of a Credential.
type CredentialStatus struct {
	Status `json:",inline"`
	// Role in the database.
	// +optional
	Role string `json:"role,omitempty"`
	// Applied is which password the role has: that of which Secret, and after which rotation.
	// +optional
	Applied string `json:"applied,omitempty"`
	// ObservedRotation is the last rotation that was carried out.
	// +optional
	ObservedRotation int64 `json:"observedRotation,omitempty"`
}

// CredentialList is a list of credentials.
//
// +kubebuilder:object:root=true
type CredentialList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Credential `json:"items"`
}
