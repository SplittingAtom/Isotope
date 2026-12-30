package project

import (
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// LabelAccepts is on a namespace that credentials may be written into, with the value "true".
// Foundry sets it on its own, and a platform administrator on any other (R-CONN-4).
const LabelAccepts = "isotope.splittingatom.io/accept-credentials"

// Accepts says whether credentials may be written into a namespace.
func Accepts(namespace *corev1.Namespace) bool {
	return namespace.Labels[LabelAccepts] == "true" && namespace.DeletionTimestamp.IsZero() && Reserved(namespace) == ""
}

// Reserved says why a namespace can never accept credentials, or nothing.
func Reserved(namespace *corev1.Namespace) string {
	switch {
	case strings.HasPrefix(namespace.Name, "kube-"):
		return "it belongs to Kubernetes"
	case namespace.Labels["app.kubernetes.io/managed-by"] == "isotope" || strings.HasPrefix(namespace.Name, Namespace("")):
		return "it is where Isotope keeps the databases of a project"
	}
	return ""
}
