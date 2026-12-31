package controller

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/apply"
	"github.com/splittingatom/isotope/internal/objectstore"
	"github.com/splittingatom/isotope/internal/project"
	"github.com/splittingatom/isotope/internal/settings"
)

const (
	// LabelProject names the project on everything made for it.
	LabelProject = "isotope.splittingatom.io/project"
	// DatabasePriorityClass is on every database pod, and on nothing else. The compute quota
	// counts by it, so that poolers do not take from what databases may use (R-GOV-4).
	DatabasePriorityClass = "isotope-database"

	projectFinalizer = "isotope.splittingatom.io/project"
	// resourceQuota and computeQuota are two objects because Kubernetes can count pods by
	// priority class, and storage and databases only without one.
	resourceQuota = "isotope-project"
	computeQuota  = "isotope-compute"

	// recheck is how soon to look again at something that nothing tells us about.
	recheck       = 5 * time.Second
	conflictRetry = 100 * time.Millisecond
	// countingTakes is more than Kubernetes needs to count a quota whose kinds it knows.
	countingTakes = 10 * time.Second
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=projects,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=projects/status,verbs=update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=projects/finalizers,verbs=update
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=databases;backups,verbs=list
// Kubernetes cannot limit who may create a Secret by its name, and it can for the rest.
// +kubebuilder:rbac:groups="",resources=secrets,verbs=create
// +kubebuilder:rbac:groups="",resources=secrets,resourceNames=isotope-object-store,verbs=patch
// +kubebuilder:rbac:groups="",resources=secrets,namespace=isotope-system,verbs=get
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=list
// +kubebuilder:rbac:groups="",resources=resourcequotas,verbs=get;list;watch;create;update;delete

// projectReconciler gives each project its namespace and quota.
type projectReconciler struct {
	client.Client
	live client.Reader
	// namespace of Isotope, where the keys of the object stores are.
	namespace string
	// labels go on every namespace.
	labels   map[string]string
	settings settings.Source
}

func (r *projectReconciler) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.Project{}).
		Owns(&corev1.Namespace{}).
		Owns(&corev1.ResourceQuota{}).
		// New keys of its store have to reach it. The store's status changes with every test.
		Watches(&v1alpha1.ObjectStore{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, store client.Object) []ctrl.Request {
			var projects v1alpha1.ProjectList
			if err := r.List(ctx, &projects); err != nil {
				return nil
			}
			var requests []ctrl.Request
			for _, p := range projects.Items {
				if p.Spec.ObjectStore == store.GetName() {
					requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKey{Name: p.Name}})
				}
			}
			return requests
		})).
		Watches(&v1alpha1.PlatformSettings{}, everyone(r, &v1alpha1.ProjectList{}), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		// What its databases use is in its status.
		Watches(&v1alpha1.Database{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, db client.Object) []ctrl.Request {
			name, ok := strings.CutPrefix(db.GetNamespace(), project.Namespace(""))
			if !ok {
				return nil
			}
			return []ctrl.Request{{NamespacedName: client.ObjectKey{Name: name}}}
		})).
		Complete(r)
}

// Reconcile makes one project what it asks to be.
func (r *projectReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	result, err := r.reconcile(ctx, request)
	if apierrors.IsConflict(err) {
		// Somebody, often this controller a moment ago, wrote it first. Nothing is wrong.
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	}
	return result, err
}

func (r *projectReconciler) reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var p v1alpha1.Project
	if err := r.Get(ctx, request.NamespacedName, &p); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !p.DeletionTimestamp.IsZero() {
		return r.delete(ctx, &p)
	}
	if controllerutil.AddFinalizer(&p, projectFinalizer) {
		if err := r.Update(ctx, &p); err != nil {
			return ctrl.Result{}, err
		}
	}
	found, err := r.provide(ctx, &p)
	if apierrors.IsConflict(err) {
		return ctrl.Result{}, err
	}
	if err != nil {
		found = state{v1alpha1.PhaseFailed, "Error", err.Error()}
	}
	if statusErr := r.report(ctx, &p, found); err == nil {
		err = statusErr
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if found.phase != v1alpha1.PhaseReady {
		return ctrl.Result{RequeueAfter: recheck}, nil
	}
	return ctrl.Result{}, nil
}

// provide makes the namespace and its quotas what the project asks for.
func (r *projectReconciler) provide(ctx context.Context, p *v1alpha1.Project) (state, error) {
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: project.Namespace(p.Name)}}
	err := r.live.Get(ctx, client.ObjectKeyFromObject(namespace), namespace)
	switch {
	case client.IgnoreNotFound(err) != nil:
		return state{}, err
	case err == nil && !namespace.DeletionTimestamp.IsZero():
		return state{v1alpha1.PhasePending, "NamespaceTerminating",
			fmt.Sprintf("Waiting for an earlier namespace %q to be gone.", namespace.Name)}, nil
	case err == nil && !project.Owns(p, namespace):
		return state{v1alpha1.PhaseFailed, "NamespaceTaken",
			fmt.Sprintf("The namespace %q already exists and is not this project's. Isotope leaves it alone; use another project name.", namespace.Name)}, nil
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, namespace, func() error {
		if err := r.own(p, namespace); err != nil {
			return err
		}
		maps.Copy(namespace.Labels, r.labels)
		return nil
	}); err != nil {
		return state{}, err
	}
	p.Status.Namespace = namespace.Name

	limits, err := r.settings.Get(ctx)
	if err != nil {
		return state{}, err
	}
	p.Status.Quota = project.Effective(p.Spec.Quota, limits.DefaultQuota)
	used, err := project.Used(ctx, r.Client, p.Name, "")
	if err != nil {
		return state{}, err
	}
	p.Status.Used = used.Quota()
	counted := true
	for name, spec := range quotas(p.Status.Quota) {
		quota := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace.Name}}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, quota, func() error {
			// Only what differs in meaning: "1000m" and "1" are the same limit.
			if !equality.Semantic.DeepEqual(quota.Spec, spec) {
				quota.Spec = spec
			}
			return r.own(p, quota)
		}); err != nil {
			return state{}, err
		}
		if counts(quota) {
			continue
		}
		counted = false
		if neverCounted(quota) && time.Since(quota.CreationTimestamp.Time) > countingTakes {
			if err := r.Delete(ctx, quota, client.Preconditions{UID: &quota.UID}); client.IgnoreNotFound(err) != nil {
				return state{}, err
			}
		}
	}
	if !counted {
		return state{v1alpha1.PhasePending, "QuotaNotCounted", "Waiting for Kubernetes to count what the project uses."}, nil
	}
	if p.Spec.ObjectStore == "" {
		return state{v1alpha1.PhaseReady, "NoObjectStore", "Ready, but no database can be created until the project has an object store for backups."}, nil
	}
	if ok, err := r.copyKeys(ctx, p); err != nil {
		return state{}, err
	} else if !ok {
		return state{v1alpha1.PhaseReady, "NoObjectStoreKeys", fmt.Sprintf("Ready, but no database can be created: the object store %q does not exist or has no keys.", p.Spec.ObjectStore)}, nil
	}
	return state{v1alpha1.PhaseReady, "Ready", "The project's namespace and quota are in place."}, nil
}

// copyKeys puts the keys of the project's store where its databases can use them, and says
// whether there are any.
func (r *projectReconciler) copyKeys(ctx context.Context, p *v1alpha1.Project) (bool, error) {
	var store v1alpha1.ObjectStore
	if err := r.Get(ctx, client.ObjectKey{Name: p.Spec.ObjectStore}, &store); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	keys, err := objectstore.KeysOf(ctx, r.live, r.namespace, store.Spec)
	if err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return true, apply.Object(ctx, r.Client, p, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: project.StoreSecret, Namespace: project.Namespace(p.Name)}, Data: map[string][]byte{
		objectstore.SecretKeyID: []byte(keys.AccessKeyID), objectstore.SecretAccess: []byte(keys.SecretAccessKey), objectstore.SecretRegion: []byte(store.Spec.Region),
	}}, map[string]string{LabelProject: p.Name})
}

// counts says whether Kubernetes enforces the quota as it is written now. Before that it
// refuses everything the quota is about, with a message nobody understands.
func counts(quota *corev1.ResourceQuota) bool {
	for name, limit := range quota.Spec.Hard {
		enforced, ok := quota.Status.Hard[name]
		_, used := quota.Status.Used[name]
		if !ok || !used || enforced.Cmp(limit) != 0 {
			return false
		}
	}
	return true
}

// neverCounted says whether Kubernetes made the quota without knowing one of its kinds yet, as
// happens in the first minute after Isotope is installed. It looks at such a quota again only
// after five minutes, and at a new one at once. Replacing it loses nothing: a project is not
// ready before its quota counts.
func neverCounted(quota *corev1.ResourceQuota) bool {
	for name := range quota.Spec.Hard {
		if _, used := quota.Status.Used[name]; !used {
			return true
		}
	}
	return false
}

func (r *projectReconciler) own(p *v1alpha1.Project, object client.Object) error {
	labels := object.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels["app.kubernetes.io/managed-by"] = "isotope"
	labels[LabelProject] = p.Name
	object.SetLabels(labels)
	return controllerutil.SetControllerReference(p, object, r.Scheme())
}

// quotas mirrors a project's quota in Kubernetes' terms, by object name.
func quotas(quota v1alpha1.Quota) map[string]corev1.ResourceQuotaSpec {
	cpu, memory := project.Compute(quota)
	return map[string]corev1.ResourceQuotaSpec{
		resourceQuota: {Hard: corev1.ResourceList{
			corev1.ResourceRequestsStorage:                                        *quota.Storage,
			"count/databases." + corev1.ResourceName(v1alpha1.GroupVersion.Group): *resource.NewQuantity(int64(*quota.Databases), resource.DecimalSI),
		}},
		computeQuota: {
			Hard: corev1.ResourceList{corev1.ResourceRequestsCPU: cpu, corev1.ResourceRequestsMemory: memory},
			ScopeSelector: &corev1.ScopeSelector{MatchExpressions: []corev1.ScopedResourceSelectorRequirement{{
				ScopeName: corev1.ResourceQuotaScopePriorityClass, Operator: corev1.ScopeSelectorOpIn, Values: []string{DatabasePriorityClass},
			}}},
		},
	}
}

// delete removes the namespace once nothing in it is worth keeping. The admission check has
// refused the delete before this unless a database was created at the same moment, or the check
// was not running.
func (r *projectReconciler) delete(ctx context.Context, p *v1alpha1.Project) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(p, projectFinalizer) {
		return ctrl.Result{}, nil
	}
	remaining, err := project.Remaining(ctx, r.live, p)
	if err != nil {
		return ctrl.Result{}, err
	}
	if remaining != "" {
		return ctrl.Result{RequeueAfter: recheck}, r.report(ctx, p, state{v1alpha1.PhaseDeleting, "NotEmpty",
			"The project still has " + remaining + ". It goes when they are deleted."})
	}
	var namespace corev1.Namespace
	err = r.live.Get(ctx, client.ObjectKey{Name: project.Namespace(p.Name)}, &namespace)
	if client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, err
	}
	if apierrors.IsNotFound(err) || !project.Owns(p, &namespace) {
		controllerutil.RemoveFinalizer(p, projectFinalizer)
		return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, p))
	}
	if namespace.DeletionTimestamp.IsZero() {
		// Postgres pods may take up to 30 minutes to stop. Kubernetes plans for that when it finds
		// one in a namespace it removes, and does not look again for half of that time, although
		// the pod is gone in seconds.
		var pods corev1.PodList
		if err := r.live.List(ctx, &pods, client.InNamespace(namespace.Name)); err != nil {
			return ctrl.Result{}, err
		}
		if slices.ContainsFunc(pods.Items, func(pod corev1.Pod) bool { return pod.Spec.PriorityClassName == DatabasePriorityClass }) {
			return ctrl.Result{RequeueAfter: recheck}, r.report(ctx, p, state{v1alpha1.PhaseDeleting, "Stopping", "Waiting for the last databases to finish stopping."})
		}
		if err := r.Delete(ctx, &namespace, client.Preconditions{UID: &namespace.UID}); client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{RequeueAfter: recheck}, r.report(ctx, p, state{v1alpha1.PhaseDeleting, "Deleting", "The project's namespace is being removed."})
}

func (r *projectReconciler) report(ctx context.Context, p *v1alpha1.Project, found state) error {
	found.write(&p.Status.Status, p.Generation)
	var now v1alpha1.Project
	if err := r.Get(ctx, client.ObjectKeyFromObject(p), &now); err != nil {
		return client.IgnoreNotFound(err)
	}
	if equality.Semantic.DeepEqual(now.Status, p.Status) {
		return nil
	}
	return r.Status().Update(ctx, p)
}
