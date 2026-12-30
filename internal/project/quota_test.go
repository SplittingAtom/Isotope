package project_test

import (
	"sync"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/project"
)

// The race detector fails this when two callers share what they are given.
func TestDefaultsCanBeUsedAtOnce(t *testing.T) {
	amount, databases := func() *resource.Quantity { return resource.NewQuantity(1<<30, resource.BinarySI) }, int32(1)
	defaults := v1alpha1.Quota{CPU: amount(), Memory: amount(), Storage: amount(), Databases: &databases}
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			q := project.Effective(v1alpha1.Quota{}, defaults)
			_, memory := project.Compute(q)
			if q.CPU.String() != "1Gi" || q.Memory.String() != "1Gi" || q.Storage.String() != "1Gi" || memory.String() != "1472Mi" {
				t.Errorf("got %s, %s, %s and %s", q.CPU, q.Memory, q.Storage, &memory)
			}
		})
	}
	all.Wait()
}
