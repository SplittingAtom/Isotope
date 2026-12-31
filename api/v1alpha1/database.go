package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EngineName names a database engine.
type EngineName string

// EnginePostgres is the only engine of version 1.
const EnginePostgres EngineName = "postgres"

// The values of a Database's flavor, shape and state.
const (
	FlavorStandard = "standard"
	FlavorVector   = "vector"

	ShapeSingle          = "single"
	ShapeHighlyAvailable = "highly-available"

	StateRunning = "running"
	StateStopped = "stopped"
)

// Database is one database, with its own compute, storage and backups.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=isodb,categories=isotope
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Flavor",type=string,JSONPath=`.spec.flavor`
// +kubebuilder:printcolumn:name="Preset",type=string,JSONPath=`.spec.preset`
// +kubebuilder:printcolumn:name="Storage",type=string,JSONPath=`.spec.storage`
// +kubebuilder:printcolumn:name="Shape",type=string,JSONPath=`.spec.shape`
// +kubebuilder:printcolumn:name="Operation",type=string,JSONPath=`.status.lastOperation.type`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 40 && self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')",message="a database name is at most 40 lowercase letters, digits and dashes, and starts with a letter"
type Database struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec DatabaseSpec `json:"spec"`
	// +optional
	Status DatabaseStatus `json:"status,omitempty"`
}

// DatabaseSpec keeps what any engine has apart from the postgres section.
//
// +kubebuilder:validation:XValidation:rule="has(self.origin) == has(oldSelf.origin) && (!has(self.origin) || self.origin == oldSelf.origin)",message="the origin of a database cannot change"
// +kubebuilder:validation:XValidation:rule="self.engine != 'postgres' || has(self.postgres)",message="a postgres database needs a postgres section with a version"
type DatabaseSpec struct {
	// Engine that runs the database.
	// +kubebuilder:validation:Enum=postgres
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the engine of a database cannot change"
	// +kubebuilder:default=postgres
	// +optional
	Engine EngineName `json:"engine,omitempty"`
	// Flavor is a preset: "vector" is "standard" with pgvector enabled and memory set for it.
	// +kubebuilder:validation:Enum=standard;vector
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the flavor of a database cannot change; enable the vector extension instead"
	// +kubebuilder:default=standard
	// +optional
	Flavor string `json:"flavor,omitempty"`
	// Preset names the ComputePreset that gives the database its CPU and memory.
	// +kubebuilder:validation:MinLength=1
	Preset string `json:"preset"`
	// Storage of each instance. It can grow and never shrink.
	Storage resource.Quantity `json:"storage"`
	// StorageGrowthLimit turns on automatic growth, up to this size. Left out, storage grows
	// only when somebody asks.
	// +optional
	StorageGrowthLimit *resource.Quantity `json:"storageGrowthLimit,omitempty"`
	// Shape is one instance, or a primary and a replica on different nodes.
	// +kubebuilder:validation:Enum=single;highly-available
	// +kubebuilder:default=single
	// +optional
	Shape string `json:"shape,omitempty"`
	// ReadReplicas on top of what the shape has.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=5
	// +kubebuilder:default=0
	// +optional
	ReadReplicas int32 `json:"readReplicas,omitempty"`
	// State the database should be in. A stopped one keeps its storage, backups, credentials
	// and endpoints.
	// +kubebuilder:validation:Enum=running;stopped
	// +kubebuilder:default=running
	// +optional
	State string `json:"state,omitempty"`
	// DeletionProtection refuses a delete while it is on. Left out, it is on for a
	// highly available database and off for a single one.
	// +optional
	DeletionProtection *bool `json:"deletionProtection,omitempty"`
	// +kubebuilder:default={retentionDays: 7}
	// +optional
	Backup BackupPolicy `json:"backup,omitempty"`
	// MaintenanceWindow overrides the project's.
	// +optional
	MaintenanceWindow *MaintenanceWindow `json:"maintenanceWindow,omitempty"`
	// UpgradeNotBefore puts a minor upgrade off, up to the administrator's limit. It then comes in
	// the first maintenance window from this time on.
	// +optional
	UpgradeNotBefore *metav1.Time `json:"upgradeNotBefore,omitempty"`
	// +optional
	Exposure Exposure `json:"exposure,omitempty"`
	// SQLWriters are the email addresses of the members of the project who may change data with
	// SQL through Isotope. Whoever manages the database may without being listed, and nobody
	// else.
	// +kubebuilder:validation:MaxItems=50
	// +kubebuilder:validation:items:MaxLength=254
	// +kubebuilder:validation:items:Pattern=`^[^@\s]+@[^@\s]+$`
	// +listType=set
	// +optional
	SQLWriters []string `json:"sqlWriters,omitempty"`
	// Postgres holds what only Postgres has.
	// +optional
	Postgres *PostgresSpec `json:"postgres,omitempty"`
	// Origin is where a restored database came from. A Restore sets it.
	// +optional
	Origin *Origin `json:"origin,omitempty"`
}

// Origin is the backups a database was made from.
type Origin struct {
	// From is the database they are of.
	From string `json:"from"`
	// Database is the name that the data has inside: that of the first database it was in.
	// +kubebuilder:validation:MinLength=1
	Database string `json:"database"`
	// Path is their folder in the project's object store.
	// +kubebuilder:validation:MinLength=1
	Path string `json:"path"`
	// BackupID is the engine's own name of one backup, to restore exactly that.
	// +optional
	BackupID string `json:"backupID,omitempty"`
	// PointInTime to restore to. Without it and a backup, it is the latest state.
	// +optional
	PointInTime *metav1.Time `json:"pointInTime,omitempty"`
}

// Inside is the name that a database with these settings has within its engine.
func Inside(name string, s *DatabaseSpec) string {
	if s.Origin != nil {
		return s.Origin.Database
	}
	return name
}

// BackupPolicy is what can be chosen about the backups every database has.
type BackupPolicy struct {
	// RetentionDays is how far back the database can be restored to.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=7
	// +optional
	RetentionDays int32 `json:"retentionDays,omitempty"`
}

// Exposure is about access from outside the cluster.
//
// +kubebuilder:validation:XValidation:rule="!has(self.external) || !self.external || (has(self.allowedAddresses) && self.allowedAddresses.size() > 0)",message="external access needs at least one entry in allowedAddresses, such as 203.0.113.7/32"
type Exposure struct {
	// +optional
	External bool `json:"external,omitempty"`
	// AllowedAddresses are the address ranges that may connect, in CIDR form.
	// +listType=set
	// +kubebuilder:validation:MaxItems=50
	// +kubebuilder:validation:items:MaxLength=43
	// +kubebuilder:validation:items:XValidation:rule="isCIDR(self)",message="an allowed address is a range such as 203.0.113.7/32"
	// +optional
	AllowedAddresses []string `json:"allowedAddresses,omitempty"`
}

// PostgresSpec holds what only Postgres has.
type PostgresSpec struct {
	// Version is the major version, such as "18". The catalog says which are on offer. A higher one
	// upgrades the database, which does not serve meanwhile. When that fails, it runs the version it
	// had, and this says so again.
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]$`
	Version string `json:"version"`
	// Release is the published release that the database was last upgraded to, as its status names
	// it. The maintenance window sets it, and so does who applies an upgrade early.
	// +kubebuilder:validation:MaxLength=30
	// +optional
	Release string `json:"release,omitempty"`
	// Extensions to have enabled, by the name CREATE EXTENSION takes.
	// +listType=set
	// +kubebuilder:validation:MaxItems=50
	// +kubebuilder:validation:items:MaxLength=63
	// +optional
	Extensions []string `json:"extensions,omitempty"`
	// Parameters that differ from their default. The ParameterPolicy says which may be set.
	// +kubebuilder:validation:MaxProperties=100
	// +optional
	Parameters map[string]string `json:"parameters,omitempty"`
}

// DatabaseStatus is the observed state of a Database.
type DatabaseStatus struct {
	Status `json:",inline"`
	// Endpoints are stable for the life of the database.
	// +optional
	Endpoints *Endpoints `json:"endpoints,omitempty"`
	// Version running now, such as "18.4".
	// +optional
	Version string `json:"version,omitempty"`
	// Instances that should run, and that are ready.
	// +optional
	Instances int32 `json:"instances,omitempty"`
	// +optional
	ReadyInstances int32 `json:"readyInstances,omitempty"`
	// StorageUsedPercent is how much of its storage the database uses.
	// +optional
	StorageUsedPercent int32 `json:"storageUsedPercent,omitempty"`
	// +optional
	Recovery *RecoveryStatus `json:"recovery,omitempty"`
	// Upgrade is the minor upgrade that waits for its maintenance window.
	// +optional
	Upgrade *UpgradeStatus `json:"upgrade,omitempty"`
	// MajorUpgrade is the last upgrade to another major version, or the one that is running.
	// +optional
	MajorUpgrade *MajorUpgradeStatus `json:"majorUpgrade,omitempty"`
}

// MajorUpgradeStatus says between which versions, and when the database did not serve.
type MajorUpgradeStatus struct {
	// From is the version it ran before, such as "18.7".
	From string `json:"from"`
	// To is the major version, such as "19".
	To string `json:"to"`
	// StoppedAt is when it stopped serving.
	// +optional
	StoppedAt *metav1.Time `json:"stoppedAt,omitempty"`
	// ServingAt is when it served again, with the new version.
	// +optional
	ServingAt *metav1.Time `json:"servingAt,omitempty"`
	// Failure says why it failed, when it did. The database runs the version it had.
	// +optional
	Failure string `json:"failure,omitempty"`
}

// UpgradeStatus is a minor upgrade that was published and not applied yet.
type UpgradeStatus struct {
	// Version it brings, such as "18.5".
	Version string `json:"version"`
	// Release is what to set in the spec to have it now.
	Release string `json:"release"`
	// Since is when an upgrade was first there for this database.
	Since metav1.Time `json:"since"`
	// DueAt is when it is applied.
	DueAt metav1.Time `json:"dueAt"`
	// DeferrableUntil is how far it can be put off.
	DeferrableUntil metav1.Time `json:"deferrableUntil"`
}

// Endpoints are host names inside the cluster, and the address from outside.
type Endpoints struct {
	Pooled string `json:"pooled"`
	Direct string `json:"direct"`
	// ReadOnly exists when there are replicas.
	// +optional
	ReadOnly string `json:"readOnly,omitempty"`
	// External is a host name and port, while access from outside is on.
	// +optional
	External string `json:"external,omitempty"`
}

// RecoveryStatus says how well the database is backed up.
type RecoveryStatus struct {
	// EarliestPoint and LatestPoint bound the times the database can be restored to.
	// +optional
	EarliestPoint *metav1.Time `json:"earliestPoint,omitempty"`
	// +optional
	LatestPoint *metav1.Time `json:"latestPoint,omitempty"`
	// +optional
	LastBackupAt *metav1.Time `json:"lastBackupAt,omitempty"`
	// LastArchivedPosition is the last log position in the object store.
	// +optional
	LastArchivedPosition string `json:"lastArchivedPosition,omitempty"`
}

// DatabaseList is a list of databases.
//
// +kubebuilder:object:root=true
type DatabaseList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Database `json:"items"`
}

// Protected says whether a delete is refused (R-LIFE-3). Unless it was chosen, a highly available
// database is.
func (s *DatabaseSpec) Protected() bool {
	if s.DeletionProtection != nil {
		return *s.DeletionProtection
	}
	return s.Shape == ShapeHighlyAvailable
}
