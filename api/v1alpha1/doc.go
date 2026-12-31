// Package v1alpha1 holds Isotope's resources, the source of truth for desired state.
//
// No field of any resource holds a secret. Where one is needed, the resource names a
// Kubernetes Secret.
//
// +kubebuilder:object:generate=true
// +groupName=isotope.splittingatom.io
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// GroupVersion is the API group and version of every kind here.
var GroupVersion = schema.GroupVersion{Group: "isotope.splittingatom.io", Version: "v1alpha1"}

// AcceptCredentialsLabel set to "true" on a namespace lets Isotope write credentials into it.
const AcceptCredentialsLabel = "isotope.splittingatom.io/accept-credentials"

// AddToScheme registers every kind, for a typed client.
func AddToScheme(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion,
		&Project{}, &ProjectList{}, &Database{}, &DatabaseList{}, &DeletedDatabase{}, &DeletedDatabaseList{}, &Credential{}, &CredentialList{},
		&Backup{}, &BackupList{}, &Restore{}, &RestoreList{}, &UpgradeCheck{}, &UpgradeCheckList{}, &Operation{}, &OperationList{},
		&PostgresCatalog{}, &PostgresCatalogList{}, &ComputePreset{}, &ComputePresetList{},
		&ObjectStore{}, &ObjectStoreList{}, &ParameterPolicy{}, &ParameterPolicyList{}, &PlatformSettings{}, &PlatformSettingsList{})
	metav1.AddToGroupVersion(scheme, GroupVersion)
	return nil
}
