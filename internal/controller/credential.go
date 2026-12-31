package controller

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/project"
)

const (
	credentialFinalizer = "isotope.splittingatom.io/credential" //nolint:gosec // A name.
	// annotationCredential on a Secret is the id of the credential it is for. Isotope writes to
	// and deletes no other Secret.
	annotationCredential = "isotope.splittingatom.io/credential" //nolint:gosec // A name.
	// annotationRotation is which of the credential's passwords the Secret has.
	annotationRotation = "isotope.splittingatom.io/rotation"

	// credentialEvery is how often to look whether a Secret is still there.
	credentialEvery = 10 * time.Minute
)

// The Secrets of applications have names of their owners' choice, in namespaces that are not
// known here. Kubernetes cannot narrow this down to those that accept credentials.
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;create;update;delete
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=credentials,verbs=get;list;watch;patch;delete
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=credentials/status,verbs=update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=credentials/finalizers,verbs=update

// credentialReconciler gives each credential its role in the database, and an application its
// Secret, and takes both away again.
type credentialReconciler struct {
	client.Client
	engines    engine.Set
	operations operations
}

// note puts the beginning or the end of a superuser credential in the history of its database. To
// do it again changes nothing.
func (r *credentialReconciler) note(ctx context.Context, cred *v1alpha1.Credential, what string, request operation.Request, message string) error {
	_, err := r.operations.record(ctx, cred.Namespace, operation.Name(cred, what), cred.Spec.Database, request, func(s *v1alpha1.OperationStatus) {
		finish(s, v1alpha1.OperationSucceeded, message)
	})
	return err
}

// ended is note for the end, by its time or by somebody.
func (r *credentialReconciler) ended(ctx context.Context, cred *v1alpha1.Credential, db *v1alpha1.Database) error {
	if cred.Spec.Access != v1alpha1.AccessSuperuser || cred.Status.Applied == "" {
		return nil
	}
	request := operation.RequestOf(cred, operation.Name(cred, operation.SuperuserEnd), false, v1alpha1.OperationSuperuserEnd)
	message := fmt.Sprintf("The superuser credential %s was revoked before its time.", cred.Name)
	switch isotope := (v1alpha1.Requester{Kind: "system", Name: "Isotope"}); {
	case !time.Now().Before(cred.Spec.Person.ExpiresAt.Time):
		request.Requester, message = isotope, fmt.Sprintf("The time of the superuser credential %s was over.", cred.Name)
	case db == nil || !db.DeletionTimestamp.IsZero():
		request.Requester, message = isotope, fmt.Sprintf("The superuser credential %s ended with its database.", cred.Name)
	}
	return r.note(ctx, cred, operation.SuperuserEnd, request, message)
}

func (r *credentialReconciler) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.Credential{}).
		// One that waits goes on when its database runs, and replicas are in the Secret.
		Watches(&v1alpha1.Database{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, db client.Object) []ctrl.Request {
			var all v1alpha1.CredentialList
			if err := r.List(ctx, &all, client.InNamespace(db.GetNamespace())); err != nil {
				return nil
			}
			var requests []ctrl.Request
			for _, c := range all.Items {
				if c.Spec.Database == db.GetName() {
					requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&c)})
				}
			}
			return requests
		})).
		Complete(r)
}

// Reconcile makes one credential work, or stop working.
func (r *credentialReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	result, err := r.reconcile(ctx, request)
	if apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) {
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	}
	return result, err
}

func (r *credentialReconciler) reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var cred v1alpha1.Credential
	if err := r.Get(ctx, request.NamespacedName, &cred); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	db := &v1alpha1.Database{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: cred.Namespace, Name: cred.Spec.Database}, db); apierrors.IsNotFound(err) {
		db = nil
	} else if err != nil {
		return ctrl.Result{}, err
	}
	if !cred.DeletionTimestamp.IsZero() {
		return r.revoke(ctx, &cred, db)
	}
	person := cred.Spec.Person
	if person != nil && !time.Now().Before(person.ExpiresAt.Time) {
		return ctrl.Result{}, client.IgnoreNotFound(r.Delete(ctx, &cred, client.Preconditions{UID: &cred.UID}))
	}
	if db == nil || !db.DeletionTimestamp.IsZero() {
		return ctrl.Result{RequeueAfter: recheck}, r.report(ctx, &cred, state{v1alpha1.PhaseFailed, "NoDatabase", fmt.Sprintf("There is no database %q.", cred.Spec.Database)})
	}
	found := cred.DeepCopy()
	controllerutil.AddFinalizer(&cred, credentialFinalizer)
	// It goes when its database does.
	if err := controllerutil.SetOwnerReference(db, &cred, r.Scheme()); err != nil {
		return ctrl.Result{}, err
	}
	if !equality.Semantic.DeepEqual(found.ObjectMeta, cred.ObjectMeta) {
		if err := r.Patch(ctx, &cred, locked(found)); err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
	}
	seen, err := r.issue(ctx, &cred, db)
	if err != nil && !apierrors.IsConflict(err) && !apierrors.IsAlreadyExists(err) {
		// The words of a server or a network. None of them has seen a password.
		seen = state{v1alpha1.PhasePending, "Error", "The credential does not work yet: " + err.Error()}
	} else if err != nil {
		return ctrl.Result{}, err
	}
	if reportErr := r.report(ctx, &cred, seen); reportErr != nil {
		return ctrl.Result{}, reportErr
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if seen.phase != v1alpha1.PhaseReady {
		return ctrl.Result{RequeueAfter: recheck}, nil
	}
	again := credentialEvery
	if person != nil {
		again = min(again, time.Until(person.ExpiresAt.Time)+time.Second)
	}
	return ctrl.Result{RequeueAfter: again}, nil
}

// issue gives the credential its password and the role the same one.
func (r *credentialReconciler) issue(ctx context.Context, cred *v1alpha1.Credential, db *v1alpha1.Database) (state, error) {
	e, err := r.engines.For(db)
	if err != nil {
		return state{v1alpha1.PhaseFailed, "UnknownEngine", err.Error()}, nil
	}
	if db.Status.Phase == v1alpha1.PhaseStopped || db.Status.Version == "" || db.Status.ReadyInstances == 0 {
		return state{v1alpha1.PhasePending, "WaitingForDatabase", "The credential works as soon as the database runs."}, nil
	}
	if cred.Status.Role == "" {
		// Written down before it is made: what revokes a credential goes by this.
		cred.Status.Role = e.Role(cred.Name)
		if err := r.report(ctx, cred, state{v1alpha1.PhasePending, "Issuing", "The credential is being made."}); err != nil {
			return state{}, err
		}
	}
	login := engine.Login{Role: cred.Status.Role, Access: cred.Spec.Access}
	applied := "person"
	if person := cred.Spec.Person; person != nil {
		login.Verifier, login.ValidUntil = person.Verifier, &person.ExpiresAt.Time
	} else {
		secret, problem, err := r.deliver(ctx, e, cred, db)
		if err != nil || problem.phase != "" {
			return problem, err
		}
		applied = string(secret.UID) + "/" + secret.Annotations[annotationRotation]
		if login.Verifier, err = e.Verifier(string(secret.Data["password"])); err != nil {
			return state{}, err
		}
	}
	if cred.Status.Applied != applied {
		if err := e.Grant(ctx, r.Client, db, login); err != nil {
			return state{}, err
		}
		if login.Access == v1alpha1.AccessSuperuser {
			// Before the person hears that it works.
			request := operation.RequestOf(cred, operation.Name(cred, operation.Superuser), true, v1alpha1.OperationSuperuser)
			if err := r.note(ctx, cred, operation.Superuser, request, fmt.Sprintf("%s ends at %s at the latest.", cred.Name, login.ValidUntil.UTC().Format(time.RFC3339))); err != nil {
				return state{}, err
			}
		}
		cred.Status.Applied, cred.Status.ObservedRotation = applied, cred.Spec.Rotation
	}
	return state{v1alpha1.PhaseReady, "Ready", "The credential works."}, nil
}

// deliver writes the Secret of an application, or says why it cannot.
func (r *credentialReconciler) deliver(ctx context.Context, e engine.Engine, cred *v1alpha1.Credential, db *v1alpha1.Database) (*corev1.Secret, state, error) {
	target := cred.Spec.Application
	var namespace corev1.Namespace
	if err := r.Get(ctx, client.ObjectKey{Name: target.Namespace}, &namespace); client.IgnoreNotFound(err) != nil {
		return nil, state{}, err
	}
	if !project.Accepts(&namespace) {
		return nil, state{v1alpha1.PhaseFailed, "NamespaceNotAdmitted", fmt.Sprintf("The namespace %q does not accept credentials. A platform administrator can admit it.", target.Namespace)}, nil
	}
	secret := &corev1.Secret{}
	err := r.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: target.SecretName}, secret)
	if client.IgnoreNotFound(err) != nil {
		return nil, state{}, err
	}
	missing := err != nil
	if !missing && secret.Annotations[annotationCredential] != string(cred.UID) {
		return nil, state{v1alpha1.PhaseFailed, "SecretTaken", fmt.Sprintf("The namespace %q already has a Secret %q that is not this credential's. Isotope leaves it alone; issue the credential with another Secret name.", target.Namespace, target.SecretName)}, nil
	}
	certificate, err := e.Certificate(ctx, r.Client, db)
	if err != nil {
		return nil, state{}, err
	}
	rotation := strconv.FormatInt(cred.Spec.Rotation, 10)
	password := string(secret.Data["password"])
	if password == "" || secret.Annotations[annotationRotation] != rotation {
		password = rand.Text()
	}
	to := e.Connection(db, cred.Status.Role, password)
	wanted := secret.DeepCopy()
	wanted.Name, wanted.Namespace, wanted.Type = target.SecretName, target.Namespace, corev1.SecretTypeOpaque
	wanted.Labels, wanted.Annotations = maps.Clone(secret.Labels), maps.Clone(secret.Annotations)
	metav1.SetMetaDataLabel(&wanted.ObjectMeta, "app.kubernetes.io/managed-by", "isotope")
	metav1.SetMetaDataAnnotation(&wanted.ObjectMeta, annotationCredential, string(cred.UID))
	metav1.SetMetaDataAnnotation(&wanted.ObjectMeta, annotationRotation, rotation)
	wanted.Data = map[string][]byte{
		"host": []byte(to.Host), "port": []byte(to.Port), "database": []byte(to.Database), "user": []byte(to.User), "password": []byte(to.Password),
		"uri": []byte(to.URI), "ca.crt": certificate,
	}
	if to.ReadOnlyHost != "" {
		wanted.Data["read-only-host"], wanted.Data["read-only-uri"] = []byte(to.ReadOnlyHost), []byte(to.ReadOnlyURI)
	}
	switch {
	case missing:
		return wanted, state{}, r.Create(ctx, wanted)
	case !equality.Semantic.DeepEqual(secret, wanted):
		return wanted, state{}, r.Update(ctx, wanted)
	}
	return wanted, state{}, nil
}

// revoke takes the Secret away, then the role. With the database gone there is no role either.
func (r *credentialReconciler) revoke(ctx context.Context, cred *v1alpha1.Credential, db *v1alpha1.Database) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(cred, credentialFinalizer) {
		return ctrl.Result{}, nil
	}
	if target := cred.Spec.Application; target != nil {
		var secret corev1.Secret
		err := r.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: target.SecretName}, &secret)
		if err == nil && secret.Annotations[annotationCredential] == string(cred.UID) {
			err = r.Delete(ctx, &secret, client.Preconditions{UID: &secret.UID})
		}
		if client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, err
		}
	}
	if cred.Status.Role != "" && db != nil && db.DeletionTimestamp.IsZero() {
		if db.Status.Phase == v1alpha1.PhaseStopped {
			return ctrl.Result{RequeueAfter: recheck}, r.report(ctx, cred, state{v1alpha1.PhaseDeleting, "WaitingForDatabase", "The database is stopped, so nobody can use the credential. Its role is removed when the database starts."})
		}
		e, err := r.engines.For(db)
		if err == nil {
			err = e.Revoke(ctx, r.Client, db, cred.Status.Role)
		}
		if err != nil {
			if reportErr := r.report(ctx, cred, state{v1alpha1.PhaseDeleting, "Error", "The credential may still work: " + err.Error()}); reportErr != nil {
				return ctrl.Result{}, reportErr
			}
			return ctrl.Result{}, err
		}
	}
	if err := r.ended(ctx, cred, db); err != nil {
		return ctrl.Result{}, err
	}
	found := cred.DeepCopy()
	controllerutil.RemoveFinalizer(cred, credentialFinalizer)
	return ctrl.Result{}, client.IgnoreNotFound(r.Patch(ctx, cred, locked(found)))
}

func (r *credentialReconciler) report(ctx context.Context, cred *v1alpha1.Credential, found state) error {
	found.write(&cred.Status.Status, cred.Generation)
	var now v1alpha1.Credential
	if err := r.Get(ctx, client.ObjectKeyFromObject(cred), &now); err != nil {
		return client.IgnoreNotFound(err)
	}
	if equality.Semantic.DeepEqual(now.Status, cred.Status) {
		return nil
	}
	return client.IgnoreNotFound(r.Status().Update(ctx, cred))
}
