package controller

import (
	"strings"
	"testing"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

func TestAFailureThatPassesIsNoStep(t *testing.T) {
	failing := func() *engine.Observed {
		return &engine.Observed{Phase: v1alpha1.PhaseFailed, Reason: "NoNode", Message: "No node can run it."}
	}
	var s v1alpha1.OperationStatus
	seen := failing()
	unsettled(&s, seen, true)
	if len(s.Steps) != 1 || s.Steps[0].Name != "Starting" || seen.Phase != v1alpha1.PhasePending || seen.Reason != "Starting" || strings.Contains(seen.Message, "No node") {
		t.Errorf("before any step: %+v, %+v", s.Steps, seen)
	}
	step(&s, "Creating", "It is being made.")
	step(&s, "Starting", "It starts.") // The first one again, which is not the last of the list.
	seen = failing()
	unsettled(&s, seen, true)
	if len(s.Steps) != 2 || s.Steps[0].Phase != v1alpha1.OperationRunning || seen.Reason != "Starting" || seen.Message != "It starts." {
		t.Errorf("in a step: %+v, %+v", s.Steps, seen)
	}
	seen = failing()
	if unsettled(&s, seen, false); seen.Phase != v1alpha1.PhaseFailed {
		t.Error("a database that is changed does not say at once that it has failed, so it cannot be changed back")
	}
}
