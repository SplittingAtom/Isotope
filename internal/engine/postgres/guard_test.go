package postgres

import (
	"slices"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// who lists the namespaces that get to a port, and "*" when everybody does.
func who(policy *networkingv1.NetworkPolicy, port int) (names []string) {
	for _, rule := range policy.Spec.Ingress {
		if len(rule.From) == 0 {
			return []string{"*"}
		}
		if len(rule.Ports) > 0 && rule.Ports[0].Port.IntValue() != port {
			continue
		}
		for _, peer := range rule.From {
			if peer.NamespaceSelector != nil {
				names = append(names, peer.NamespaceSelector.MatchExpressions[0].Values...)
			}
		}
	}
	slices.Sort(names)
	return names
}

func TestWhoGetsToADatabase(t *testing.T) {
	p := postgres{namespaces: Namespaces{Isotope: "isotope", Operator: "operator", Monitoring: "monitoring"},
		external: External{Domain: "db.example.com", Port: 443, EntryPoint: "websecure", Namespace: "ingress"}}
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-shop", Name: "orders"}}
	check := func(what string, p postgres, admitted []string, instances, metrics, pooler []string) {
		t.Helper()
		policies := p.policies(db, admitted)
		for _, one := range []struct {
			at        string
			got, want []string
		}{
			{"the instances", who(policies[0], 5432), instances}, {"their metrics", who(policies[0], 9187), metrics},
			{"their status", who(policies[0], 8000), slices.DeleteFunc([]string{p.namespaces.Operator}, func(s string) bool { return s == "" })},
			{"the pooler", who(policies[1], 5432), pooler}, {"its metrics", who(policies[1], 9127), metrics},
		} {
			if !slices.Equal(one.got, one.want) {
				t.Errorf("%s: %s admit %v, want %v", what, one.at, one.got, one.want)
			}
		}
	}
	managed, scraped := []string{"isotope", "operator"}, []string{"monitoring", "operator"}
	check("a new one", p, nil, managed, scraped, managed)
	check("two credentials for one namespace", p, []string{"web", "web", "app"}, []string{"app", "isotope", "operator", "web"}, scraped, []string{"app", "isotope", "operator", "web"})
	db.Spec.Exposure.External = true
	check("open to the outside", p, nil, managed, scraped, []string{"ingress", "isotope", "operator"})
	check("where nobody is known", postgres{}, nil, nil, nil, nil)
}
