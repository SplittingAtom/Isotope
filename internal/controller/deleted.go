package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=deleteddatabases,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=deleteddatabases/status,verbs=update;patch

const deletedFinalizer = "isotope.splittingatom.io/backups"

// deletedReconciler keeps the backups of a deleted database for its retention period, and then
// removes them (R-LIFE-4).
type deletedReconciler struct {
	client.Client
	engines engine.Set
	stores  stores
}

func (r *deletedReconciler) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.DeletedDatabase{}).Complete(r)
}

// Reconcile looks whether the time of one is over.
func (r *deletedReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var d v1alpha1.DeletedDatabase
	if err := r.Get(ctx, request.NamespacedName, &d); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	left := time.Until(d.Spec.ExpiresAt.Time)
	switch {
	case !d.DeletionTimestamp.IsZero():
		if !controllerutil.ContainsFinalizer(&d, deletedFinalizer) {
			return ctrl.Result{}, nil
		}
		if err := r.expire(ctx, &d); err != nil {
			if reportErr := r.report(ctx, &d, state{v1alpha1.PhaseDeleting, "Error", "The backups are still in the object store: " + err.Error() + "."}); reportErr != nil {
				return ctrl.Result{}, reportErr
			}
			return ctrl.Result{}, err
		}
		found := d.DeepCopy()
		controllerutil.RemoveFinalizer(&d, deletedFinalizer)
		return ctrl.Result{}, client.IgnoreNotFound(r.Patch(ctx, &d, locked(found)))
	case left <= 0:
		return ctrl.Result{}, client.IgnoreNotFound(r.Delete(ctx, &d, client.Preconditions{UID: &d.UID}))
	}
	kept := "The database is deleted. It can be restored under another name until its backups expire."
	if d.Spec.UpgradedTo != "" {
		kept = "This is the database " + d.Spec.Name + " as it was before the upgrade to Postgres " + d.Spec.UpgradedTo + ". It can be restored under another name until its backups expire."
	}
	return ctrl.Result{RequeueAfter: left + time.Second}, r.report(ctx, &d, state{v1alpha1.PhaseReady, "Kept", kept})
}

// expire removes the backups, except the named ones that are still there. Those are kept until
// they are deleted (R-BKP-5), with the logs they need.
func (r *deletedReconciler) expire(ctx context.Context, d *v1alpha1.DeletedDatabase) error {
	e, err := r.engines.Named(d.Spec.Database.Engine)
	if err != nil {
		return err
	}
	store, problem, err := r.stores.of(ctx, d.Namespace)
	if err != nil {
		return err
	}
	if problem != "" {
		return errors.New(problem)
	}
	// Whatever is written there is removed, so it has to be the folder of this very database.
	was := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Name: cmp.Or(d.Spec.Name, d.Name), Namespace: d.Namespace, UID: d.Spec.UID}, Spec: d.Spec.Database}
	was.Status.Version = d.Spec.Version
	if e.BackupPath(was, store) != d.Spec.Path {
		return fmt.Errorf("the folder %q is not that of the database %q", d.Spec.Path, d.Name)
	}
	if name, err := restoring(ctx, r.stores.live, d.Namespace, d.Spec.Path); err != nil {
		return err
	} else if name != "" {
		return fmt.Errorf("the database %q is being restored from them", name)
	}
	var backups v1alpha1.BackupList
	if err := r.stores.live.List(ctx, &backups, client.InNamespace(d.Namespace)); err != nil {
		return err
	}
	var named []string
	for _, b := range backups.Items {
		if b.Status.Path == d.Spec.Path && b.Status.ID != "" {
			named = append(named, b.Status.ID)
		}
	}
	return e.Expire(ctx, store, d.Spec.Path, named)
}

func (r *deletedReconciler) report(ctx context.Context, d *v1alpha1.DeletedDatabase, found state) error {
	before := d.Status.DeepCopy()
	found.write(&d.Status.Status, d.Generation)
	if equality.Semantic.DeepEqual(*before, d.Status) {
		return nil
	}
	return client.IgnoreNotFound(r.Status().Update(ctx, d))
}

// remember notes a database that is about to be gone, so that its backups are found and expire.
func (r *databaseReconciler) remember(ctx context.Context, e engine.Engine, db *v1alpha1.Database, store engine.Store) error {
	points := db.Status.Recovery
	if points == nil || points.EarliestPoint == nil {
		return nil // It never had anything to keep.
	}
	now := metav1.Now()
	return r.note(ctx, db, &v1alpha1.DeletedDatabase{ObjectMeta: metav1.ObjectMeta{Name: db.Name, Namespace: db.Namespace, Finalizers: []string{deletedFinalizer}},
		Spec: v1alpha1.DeletedDatabaseSpec{UID: db.UID, Database: asItRan(db), Version: db.Status.Version, Path: e.BackupPath(db, store), EarliestPoint: points.EarliestPoint, LatestPoint: points.LatestPoint,
			DeletedAt: now, ExpiresAt: metav1.NewTime(now.AddDate(0, 0, int(max(db.Spec.Backup.RetentionDays, 1))))}})
}

// asItRan is the settings of a database with the major version that its files and backups are of.
func asItRan(db *v1alpha1.Database) v1alpha1.DatabaseSpec {
	spec := *db.Spec.DeepCopy()
	if major, _, _ := strings.Cut(db.Status.Version, "."); major != "" && spec.Postgres != nil {
		spec.Postgres.Version = major
	}
	return spec
}

func (r *databaseReconciler) note(ctx context.Context, db *v1alpha1.Database, d *v1alpha1.DeletedDatabase) error {
	for _, name := range []string{v1alpha1.AnnotationCreatedBy, v1alpha1.AnnotationCreatedByName} {
		if value := db.Annotations[name]; value != "" {
			metav1.SetMetaDataAnnotation(&d.ObjectMeta, name, value)
		}
	}
	err := r.Create(ctx, d)
	if !apierrors.IsAlreadyExists(err) {
		return err
	}
	// From the last try, when it is of this database.
	var there v1alpha1.DeletedDatabase
	if getErr := r.operations.live.Get(ctx, client.ObjectKeyFromObject(d), &there); getErr != nil {
		return getErr
	}
	if there.Spec.UID != db.UID {
		return err
	}
	return nil
}
