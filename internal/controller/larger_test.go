package controller

import (
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
)

func TestLarger(t *testing.T) {
	for _, test := range [][3]string{{"1Gi", "100Gi", "2Gi"}, {"10Gi", "100Gi", "13Gi"}, {"40Mi", "100Gi", "2Gi"}, {"100Gi", "110Gi", "110Gi"}, {"10G", "20G", "12Gi"}, {"1Gi", "1500Mi", "1500Mi"}} {
		if got := larger(resource.MustParse(test[0]), resource.MustParse(test[1])); got.String() != test[2] {
			t.Errorf("%s up to %s: %s, want %s", test[0], test[1], got.String(), test[2])
		}
	}
}
