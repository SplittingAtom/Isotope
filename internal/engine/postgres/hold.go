package postgres

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// A new version of the operator, of its backup plugin or of Isotope makes pods that are a little
// different, and the operator would replace those of every database at once. So it is told to
// leave them, except while a database gets something that was asked for, or renews.
const (
	// podsAnnotation tells apart what was asked for of the pods. Isotope's own changes are not in it.
	podsAnnotation = "isotope.splittingatom.io/pods"
	// releasedAnnotation is when the pods were last let go for that.
	releasedAnnotation = "isotope.splittingatom.io/released-at"
	// noticed is how long the operator has to begin. Until then a database looks healthy.
	noticed = time.Minute
)

func podsAsked(image, extensions string, preset v1alpha1.ComputePresetSpec) string {
	content, _ := json.Marshal([]any{image, extensions, preset}) // Strings, numbers and amounts, so it cannot fail.
	return fmt.Sprintf("%x", sha256.Sum256(content))[:16]
}

// hold has the operator keep the pods of a database as they are, or lets it replace them.
func hold(cluster, running *cnpgv1.Cluster, pooler client.Object, renew bool, now time.Time) {
	released := now.UTC().Format(time.RFC3339)
	if running != nil && running.Annotations[podsAnnotation] == cluster.Annotations[podsAnnotation] {
		released = running.Annotations[releasedAnnotation]
		at, err := time.Parse(time.RFC3339, released)
		settled := running.Status.Phase == cnpgv1.PhaseHealthy && running.Status.ReadyInstances >= running.Spec.Instances
		held := utils.IsPodSpecReconciliationDisabled(&running.ObjectMeta)
		if !renew && (held || settled && (err != nil || now.Sub(at) > noticed)) {
			cluster.Annotations[utils.ReconcilePodSpecAnnotationName] = string(utils.AnnotationStatusDisabled)
			pooler.SetAnnotations(map[string]string{utils.ReconcilePodSpecAnnotationName: string(utils.AnnotationStatusDisabled)})
		}
	}
	if released != "" {
		cluster.Annotations[releasedAnnotation] = released
	}
}
