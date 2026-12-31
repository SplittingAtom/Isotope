package postgres

import (
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
)

func TestTheImageGoesFirst(t *testing.T) {
	cluster := func(image, setting string) *cnpgv1.Cluster {
		return &cnpgv1.Cluster{Spec: cnpgv1.ClusterSpec{ImageName: image, PostgresConfiguration: cnpgv1.PostgresConfiguration{Parameters: map[string]string{"some.setting": setting}}}}
	}
	for _, test := range []struct {
		image, setting string
		waiting        bool
		then           string
	}{
		{"new", "new", true, "old"}, {"new", "old", false, "old"}, {"old", "new", false, "new"},
	} {
		wanted := cluster(test.image, test.setting)
		if got := imageFirst(wanted, cluster("old", "old")); got != test.waiting {
			t.Errorf("%+v: waiting is %t", test, got)
		}
		if got := wanted.Spec.PostgresConfiguration.Parameters["some.setting"]; got != test.then {
			t.Errorf("%+v: the setting is %q", test, got)
		}
	}
}
