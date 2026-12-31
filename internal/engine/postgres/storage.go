package postgres

import (
	"context"
	"fmt"
	"slices"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/invalid"
)

// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=delete
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses,verbs=get;list;watch

// phaseDiskFull is what the operator says when it does not start a server for want of storage.
// It has no name for it.
const phaseDiskFull = "Not enough disk space"

func volumes(ctx context.Context, c client.Reader, db *v1alpha1.Database) ([]corev1.PersistentVolumeClaim, error) {
	var claims corev1.PersistentVolumeClaimList
	err := c.List(ctx, &claims, client.InNamespace(db.Namespace), client.MatchingLabels{"cnpg.io/cluster": db.Name})
	return claims.Items, err
}

// homeless says why an instance finds no node to run on, or nothing.
func homeless(ctx context.Context, c client.Reader, db *v1alpha1.Database) (string, error) {
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.InNamespace(db.Namespace), client.MatchingLabels{"cnpg.io/cluster": db.Name}); err != nil {
		return "", err
	}
	for i := range pods.Items {
		if why := unschedulable(&pods.Items[i]); why != "" {
			return "No node of the cluster can run another instance, and each instance of a database needs a node of its own with room for its preset. Kubernetes says: " + why, nil
		}
	}
	return "", nil
}

func ready(pod *corev1.Pod) bool {
	return slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
}

func unschedulable(pod *corev1.Pod) string {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse && condition.Reason == corev1.PodReasonUnschedulable {
			return condition.Message
		}
	}
	return ""
}

// abandon removes a replica that finds no node, once fewer instances are wanted. The operator
// waits for every instance to run before it removes any, so it would wait for ever. The primary
// is never removed, and has to be running: what goes is a copy of what it has.
func abandon(ctx context.Context, c client.Client, db *v1alpha1.Database, running *cnpgv1.Cluster, wanted int) error {
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.InNamespace(db.Namespace), client.MatchingLabels{"cnpg.io/cluster": db.Name, "cnpg.io/podRole": "instance"}); err != nil {
		return err
	}
	primary := running.Status.CurrentPrimary
	if primary != running.Status.TargetPrimary || !slices.ContainsFunc(pods.Items, func(pod corev1.Pod) bool { return pod.Name == primary && ready(&pod) }) {
		return nil
	}
	left := len(pods.Items)
	for i := range pods.Items {
		pod := &pods.Items[i]
		if left <= wanted || pod.Name == primary || unschedulable(pod) == "" {
			continue
		}
		left--
		// The volume has the name of its instance, and goes when the pod is gone.
		claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: pod.Namespace, Name: pod.Name}}
		if err := c.Delete(ctx, claim); client.IgnoreNotFound(err) != nil {
			return err
		}
		if err := c.Delete(ctx, pod, client.Preconditions{UID: &pod.UID}); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

// growing says which volumes do not have their size yet, or nothing. The operator asks for a
// larger volume and does not look whether there is one.
func growing(ctx context.Context, c client.Reader, db *v1alpha1.Database) (string, error) {
	claims, err := volumes(ctx, c, db)
	if err != nil {
		return "", err
	}
	waiting := 0
	for _, claim := range claims {
		if has, ok := claim.Status.Capacity[corev1.ResourceStorage]; ok && has.Cmp(db.Spec.Storage) < 0 {
			waiting++
		}
	}
	if waiting == 0 {
		return "", nil
	}
	return fmt.Sprintf("The storage is growing to %s; %d of %d volumes have it.", db.Spec.Storage.String(), len(claims)-waiting, len(claims)), nil
}

// canGrow refuses more storage, now or later, where the cluster cannot enlarge a volume.
func canGrow(ctx context.Context, reader client.Reader, before, after *v1alpha1.Database) error {
	if before == nil {
		return nil // Which class its volumes will have is not known yet.
	}
	field := ""
	switch limit, had := after.Spec.StorageGrowthLimit, before.Spec.StorageGrowthLimit; {
	case after.Spec.Storage.Cmp(before.Spec.Storage) > 0:
		field = "spec.storage"
	case limit != nil && (had == nil || limit.Cmp(*had) > 0) && limit.Cmp(after.Spec.Storage) > 0:
		field = "spec.storageGrowthLimit"
	default:
		return nil
	}
	claims, err := volumes(ctx, reader, after)
	if err != nil {
		return err
	}
	for _, claim := range claims {
		if claim.Spec.StorageClassName == nil {
			continue
		}
		var class storagev1.StorageClass
		if err := reader.Get(ctx, client.ObjectKey{Name: *claim.Spec.StorageClassName}, &class); client.IgnoreNotFound(err) != nil {
			return err
		}
		if class.AllowVolumeExpansion == nil || !*class.AllowVolumeExpansion {
			return invalid.At(field, "the storage of this database stays at %s: its storage class %q does not let a volume grow. A cluster administrator can allow it, if the storage system can do it", before.Spec.Storage.String(), *claim.Spec.StorageClassName)
		}
	}
	return nil
}

// StorageUsed adds up what the primary keeps on its volume: every database, the log, and
// temporary files.
func (p postgres) StorageUsed(ctx context.Context, c client.Client, db *v1alpha1.Database) (int64, error) {
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	var used int64
	err = conn.QueryRow(ctx, `SELECT ((SELECT sum(pg_database_size(oid)) FROM pg_database) + (SELECT coalesce(sum(size), 0) FROM pg_ls_waldir()) + (SELECT coalesce(sum(size), 0) FROM pg_ls_tmpdir()))::bigint`).Scan(&used)
	return used, err
}
