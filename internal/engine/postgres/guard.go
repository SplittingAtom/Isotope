package postgres

import (
	"context"
	"slices"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/apply"
)

// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;patch

const (
	postgresPort = 5432
	// What an instance and a pooler serve their metrics at.
	instanceMetricsPort, poolerMetricsPort = 9187, 9127
)

// Namespaces are those that get to every database, each for its part. One that is empty gets to none.
type Namespaces struct {
	// Isotope manages databases, and runs the SQL of people.
	Isotope string
	// Operator is CloudNativePG, which asks each instance how it is.
	Operator string
	// Monitoring has the Prometheus that scrapes them.
	Monitoring string
}

// WithNamespaces lets those in.
func WithNamespaces(n Namespaces) Option { return func(p *postgres) { p.namespaces = n } }

func (p postgres) Guard(ctx context.Context, c client.Client, db *v1alpha1.Database, admitted []string) error {
	for _, policy := range p.policies(db, admitted) {
		if err := own(ctx, c, db, db.Name, policy); err != nil {
			return err
		}
	}
	return nil
}

// closed makes the policies of a new database before there is anything to get to. It leaves those
// that are there alone.
func (p postgres) closed(ctx context.Context, c client.Client, db *v1alpha1.Database) error {
	for _, policy := range p.policies(db, nil) {
		policy.Labels = apply.Labels(labels(db.Name))
		if err := controllerutil.SetControllerReference(db, policy, c.Scheme()); err != nil {
			return err
		}
		if err := c.Create(ctx, policy); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	return nil
}

// policies are the only ways in to the pods of a database: to its instances, and to its pooler.
func (p postgres) policies(db *v1alpha1.Database, admitted []string) []*networkingv1.NetworkPolicy {
	instances := metav1.LabelSelector{MatchLabels: map[string]string{"cnpg.io/cluster": db.Name}}
	pooler := metav1.LabelSelector{MatchLabels: map[string]string{"cnpg.io/poolerName": poolerName(db)}}
	policy := func(name string, pods metav1.LabelSelector, rules ...networkingv1.NetworkPolicyIngressRule) *networkingv1.NetworkPolicy {
		// A rule without anybody in it would let in everybody.
		rules = slices.DeleteFunc(rules, func(r networkingv1.NetworkPolicyIngressRule) bool { return len(r.From) == 0 })
		return &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: db.Namespace},
			Spec: networkingv1.NetworkPolicySpec{PodSelector: pods, PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}, Ingress: rules}}
	}
	clients := append([]string{p.namespaces.Isotope}, admitted...)
	through := slices.Clone(clients)
	if db.Spec.Exposure.External && p.external.Domain != "" {
		through = append(through, p.external.Namespace)
	}
	return []*networkingv1.NetworkPolicy{
		policy(db.Name, instances,
			networkingv1.NetworkPolicyIngressRule{From: []networkingv1.NetworkPolicyPeer{{PodSelector: &instances}}},
			networkingv1.NetworkPolicyIngressRule{From: []networkingv1.NetworkPolicyPeer{{PodSelector: &pooler}}, Ports: on(postgresPort)},
			networkingv1.NetworkPolicyIngressRule{From: from(p.namespaces.Operator)},
			networkingv1.NetworkPolicyIngressRule{From: from(p.namespaces.Monitoring), Ports: on(instanceMetricsPort)},
			networkingv1.NetworkPolicyIngressRule{From: from(clients...), Ports: on(postgresPort)}),
		// With a dot, which no database has in its name, so that it is not the policy of another.
		policy(db.Name+".pooled", pooler,
			networkingv1.NetworkPolicyIngressRule{From: from(p.namespaces.Operator)},
			networkingv1.NetworkPolicyIngressRule{From: from(p.namespaces.Monitoring), Ports: on(poolerMetricsPort)},
			networkingv1.NetworkPolicyIngressRule{From: from(through...), Ports: on(postgresPort)}),
	}
}

// from is every pod of some namespaces. Kubernetes itself keeps the label with a namespace's name.
func from(namespaces ...string) []networkingv1.NetworkPolicyPeer {
	names := slices.DeleteFunc(slices.Clone(namespaces), func(name string) bool { return name == "" })
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	return []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
		{Key: corev1.LabelMetadataName, Operator: metav1.LabelSelectorOpIn, Values: slices.Compact(names)}}}}}
}

func on(number int32) []networkingv1.NetworkPolicyPort {
	protocol, to := corev1.ProtocolTCP, intstr.FromInt32(number)
	return []networkingv1.NetworkPolicyPort{{Protocol: &protocol, Port: &to}}
}
