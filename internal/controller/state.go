package controller

import (
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// state is what a reconciliation found, for the status.
type state struct {
	phase           v1alpha1.Phase
	reason, message string
}

// write puts the state in a status, in the shape every kind shares.
func (s state) write(status *v1alpha1.Status, generation int64) {
	status.Phase = s.phase
	status.ObservedGeneration = generation
	ready := metav1.ConditionFalse
	if s.phase == v1alpha1.PhaseReady {
		ready = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: ready,
		Reason: s.reason, Message: s.message, ObservedGeneration: generation})
}
