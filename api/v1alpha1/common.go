package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

const (
	// AnnotationCreatedBy is the id of the person who created a database, who may manage it as a
	// member of its project.
	AnnotationCreatedBy = "isotope.splittingatom.io/created-by"
	// AnnotationCreatedByName is that person's name at the time, for showing.
	AnnotationCreatedByName = "isotope.splittingatom.io/created-by-name"
	// AnnotationRehearsal is on a copy of a database that is there for the rehearsal of an upgrade,
	// and names the check it belongs to. Its backups are of no use to anybody.
	AnnotationRehearsal = "isotope.splittingatom.io/rehearsal"
)

// ConditionReady is the condition every kind reports. Its reason and message say what is
// missing when it is not true.
const ConditionReady = "Ready"

// ConditionStorage says whether a database has enough storage. It is false when the storage is
// nearly full, with what is done about it.
const ConditionStorage = "StorageSufficient"

// ConditionBackups says whether a database is being backed up as it should. It is false when the
// last backup failed or the log does not reach the object store, with what to do about it.
const ConditionBackups = "BackupsWork"

// Phase sums up a resource in one word. New phases can be added, so a client shows one it
// does not know as it is.
type Phase string

// The phases of every kind but Operation, which has its own.
const (
	PhasePending  Phase = "Pending"
	PhaseReady    Phase = "Ready"
	PhaseChanging Phase = "Changing"
	PhaseStopped  Phase = "Stopped"
	PhaseFailed   Phase = "Failed"
	PhaseDeleting Phase = "Deleting"
)

// Status is what every kind reports, in one shape for kubectl and the console.
type Status struct {
	// Phase sums up the state in one word.
	// +optional
	Phase Phase `json:"phase,omitempty"`
	// Conditions give the state in detail. Every kind has Ready.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// LastOperation is the latest operation on this resource.
	// +optional
	LastOperation *LastOperation `json:"lastOperation,omitempty"`
	// ObservedGeneration is the generation of the spec this status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// LastOperation is the part of an Operation worth showing on the resource it changed. It
// stays when the Operation itself is gone.
type LastOperation struct {
	// Name of the Operation.
	Name string `json:"name"`
	// Type of the operation.
	Type OperationType `json:"type"`
	// Phase the operation is in.
	Phase OperationPhase `json:"phase"`
	// Message says what happened, for a person.
	// +optional
	Message string `json:"message,omitempty"`
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`
}

// MaintenanceWindow is when, each week, work that interrupts a database may start.
type MaintenanceWindow struct {
	// +kubebuilder:validation:Enum=monday;tuesday;wednesday;thursday;friday;saturday;sunday
	Day string `json:"day"`
	// StartUTC is a time of day in UTC, such as "02:00".
	// +kubebuilder:validation:Pattern=`^([01][0-9]|2[0-3]):[0-5][0-9]$`
	StartUTC string `json:"startUTC"`
}
