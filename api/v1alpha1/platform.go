package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The kinds in this file belong to the platform administrator.

// PostgresCatalog publishes the Postgres versions and extensions databases may use.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Versions",type=string,JSONPath=`.spec.versions[*].version`
type PostgresCatalog struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec PostgresCatalogSpec `json:"spec"`
	// +optional
	Status PostgresCatalogStatus `json:"status,omitempty"`
}

// PostgresCatalogSpec lists one published minor version for each major.
type PostgresCatalogSpec struct {
	// +listType=map
	// +listMapKey=major
	// +kubebuilder:validation:MaxItems=10
	// +optional
	Versions []PostgresVersion `json:"versions,omitempty"`
}

// PostgresVersion is a major version at its published minor.
//
// +kubebuilder:validation:XValidation:rule="self.version.startsWith(self.major + '.')",message="version must be a minor version of major, such as 18.4 for 18"
type PostgresVersion struct {
	// Major version, "18" or "19".
	// +kubebuilder:validation:Enum="18";"19"
	Major string `json:"major"`
	// Version published, such as "18.4". Databases on this major move to it in their
	// maintenance window.
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]\.[0-9]+$`
	// +kubebuilder:validation:MaxLength=10
	Version string `json:"version"`
	// Image is a standard Postgres image.
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image"`
	// Extensions on offer. The administrator narrows the choice by removing entries.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=200
	// +optional
	Extensions []CatalogExtension `json:"extensions,omitempty"`
}

// CatalogExtension is an extension databases may enable.
type CatalogExtension struct {
	// Name as CREATE EXTENSION takes it.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// Image that carries the extension. Left out, it is built into Postgres.
	// +optional
	Image string `json:"image,omitempty"`
	// PreloadLibrary the server loads at start, if the extension needs one.
	// +optional
	PreloadLibrary string `json:"preloadLibrary,omitempty"`
	// Requires lists extensions that have to be enabled with it.
	// +listType=set
	// +kubebuilder:validation:MaxItems=20
	// +optional
	Requires []string `json:"requires,omitempty"`
	// Settings of Postgres that it needs to work.
	// +kubebuilder:validation:MaxProperties=20
	// +optional
	Settings map[string]string `json:"settings,omitempty"`
	// LibraryPaths are folders in the image with system libraries that it needs.
	// +listType=set
	// +kubebuilder:validation:MaxItems=20
	// +optional
	LibraryPaths []string `json:"libraryPaths,omitempty"`
	// Environment variables that it needs. ${image_root} stands for where the image is.
	// +kubebuilder:validation:MaxProperties=20
	// +optional
	Environment map[string]string `json:"environment,omitempty"`
}

// PostgresCatalogStatus is the observed state of a PostgresCatalog.
type PostgresCatalogStatus struct {
	Status `json:",inline"`
}

// PostgresCatalogList is a list of catalogs.
//
// +kubebuilder:object:root=true
type PostgresCatalogList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PostgresCatalog `json:"items"`
}

// ComputePreset is a named compute size.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="CPU",type=string,JSONPath=`.spec.cpu`
// +kubebuilder:printcolumn:name="Memory",type=string,JSONPath=`.spec.memory`
type ComputePreset struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ComputePresetSpec `json:"spec"`
	// +optional
	Status ComputePresetStatus `json:"status,omitempty"`
}

// ComputePresetSpec is the size of one instance and the settings that follow from it.
type ComputePresetSpec struct {
	CPU      resource.Quantity `json:"cpu"`
	Memory   resource.Quantity `json:"memory"`
	Postgres PostgresPreset    `json:"postgres"`
}

// PostgresPreset holds the Postgres settings of a size. Users do not set these.
type PostgresPreset struct {
	SharedBuffers      resource.Quantity `json:"sharedBuffers"`
	EffectiveCacheSize resource.Quantity `json:"effectiveCacheSize"`
	WorkMem            resource.Quantity `json:"workMem"`
	MaintenanceWorkMem resource.Quantity `json:"maintenanceWorkMem"`
	// +kubebuilder:validation:Minimum=10
	MaxConnections int32 `json:"maxConnections"`
}

// ComputePresetStatus is the observed state of a ComputePreset.
type ComputePresetStatus struct {
	Status `json:",inline"`
}

// ComputePresetList is a list of presets.
//
// +kubebuilder:object:root=true
type ComputePresetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputePreset `json:"items"`
}

// ObjectStore is a registered S3-compatible store. Its keys are in a Secret that Isotope
// creates, never here.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Bucket",type=string,JSONPath=`.spec.bucket`
// +kubebuilder:printcolumn:name="Tested",type=date,JSONPath=`.status.testedAt`
type ObjectStore struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ObjectStoreSpec `json:"spec"`
	// +optional
	Status ObjectStoreStatus `json:"status,omitempty"`
}

// ObjectStoreSpec is where the store is and which Secret holds its keys.
type ObjectStoreSpec struct {
	// EndpointURL of the store. Left out, it is AWS S3. The backup plugin logs this address,
	// so it must not carry a user or password.
	// +kubebuilder:validation:MaxLength=500
	// +kubebuilder:validation:Pattern=`^https?://[^/?#]+`
	// +kubebuilder:validation:XValidation:rule="!self.contains('@') && !self.contains('?')",message="the address must not contain a user, a password or a query; give the keys separately"
	// +optional
	EndpointURL string `json:"endpointURL,omitempty"`
	// +kubebuilder:validation:MinLength=3
	// +kubebuilder:validation:MaxLength=63
	Bucket string `json:"bucket"`
	// Prefix inside the bucket.
	// +optional
	Prefix string `json:"prefix,omitempty"`
	// +optional
	Region string `json:"region,omitempty"`
	// CredentialsSecret names the Secret, in Isotope's own namespace, that holds the keys.
	// +kubebuilder:validation:MinLength=1
	CredentialsSecret string `json:"credentialsSecret"`
}

// ObjectStoreStatus is the observed state of an ObjectStore.
type ObjectStoreStatus struct {
	Status `json:",inline"`
	// TestedAt is when Isotope last wrote to and read from the store.
	// +optional
	TestedAt *metav1.Time `json:"testedAt,omitempty"`
}

// ObjectStoreList is a list of object stores.
//
// +kubebuilder:object:root=true
type ObjectStoreList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ObjectStore `json:"items"`
}

// ParameterPolicy is the list of Postgres parameters users may set. One that is not listed is
// refused.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type ParameterPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ParameterPolicySpec `json:"spec"`
	// +optional
	Status ParameterPolicyStatus `json:"status,omitempty"`
}

// ParameterPolicySpec lists the parameters.
type ParameterPolicySpec struct {
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=400
	// +optional
	Parameters []ParameterRule `json:"parameters,omitempty"`
}

// ParameterRule says what one parameter may be set to.
//
// +kubebuilder:validation:XValidation:rule="(self.type == 'enum') == (has(self.values) && self.values.size() > 0)",message="values are needed for the type enum and for no other"
// +kubebuilder:validation:XValidation:rule="!(self.type in ['enum', 'boolean']) || (!has(self.min) && !has(self.max))",message="min and max are for the types integer, real, duration and size"
type ParameterRule struct {
	// +kubebuilder:validation:Pattern=`^[a-z_][a-z0-9_.]*$`
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// +kubebuilder:validation:Enum=boolean;integer;real;enum;duration;size
	Type string `json:"type"`
	// Min and Max bound the value, written as Postgres takes it, such as "30s". Without them
	// Postgres' own limits apply.
	// +optional
	Min string `json:"min,omitempty"`
	// +optional
	Max string `json:"max,omitempty"`
	// Values are the choices of an enum. A parameter that takes free text is an enum too.
	// +listType=set
	// +kubebuilder:validation:MaxItems=50
	// +optional
	Values []string `json:"values,omitempty"`
	// RestartRequired says that a change restarts the database.
	// +optional
	RestartRequired bool `json:"restartRequired,omitempty"`
}

// ParameterPolicyStatus is the observed state of a ParameterPolicy.
type ParameterPolicyStatus struct {
	Status `json:",inline"`
}

// ParameterPolicyList is a list of parameter policies.
//
// +kubebuilder:object:root=true
type ParameterPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ParameterPolicy `json:"items"`
}
