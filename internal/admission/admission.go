// Package admission is the check that every write to an Isotope resource passes, whoever makes
// it (R-MODEL-3). The resource definitions check what can be seen in one resource alone; this
// checks it against the others.
package admission

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/invalid"
	"github.com/splittingatom/isotope/internal/objectstore"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/project"
	"github.com/splittingatom/isotope/internal/restore"
	"github.com/splittingatom/isotope/internal/settings"
)

// Check holds what the checks need to know.
type Check struct {
	// Reader without a cache: what was written a moment ago has to count.
	Reader  client.Reader
	Engines engine.Set
	// Settings are the limits of the installation.
	Settings settings.Source
}

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=objectstores;parameterpolicies;platformsettings;projects;databases;backups;operations;upgradechecks,verbs=get;list
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-project,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=projects,verbs=create;update;delete,versions=v1alpha1,name=project.isotope.splittingatom.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-database,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=databases,verbs=create;update;delete,versions=v1alpha1,name=database.isotope.splittingatom.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-credential,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=credentials,verbs=create;update,versions=v1alpha1,name=credential.isotope.splittingatom.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-backup,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=backups,verbs=create,versions=v1alpha1,name=backup.isotope.splittingatom.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-restore,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=restores,verbs=create,versions=v1alpha1,name=restore.isotope.splittingatom.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-upgradecheck,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=upgradechecks,verbs=create,versions=v1alpha1,name=upgradecheck.isotope.splittingatom.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-computepreset,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=computepresets,verbs=create;update;delete,versions=v1alpha1,name=computepreset.isotope.splittingatom.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-objectstore,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=objectstores,verbs=update;delete,versions=v1alpha1,name=objectstore.isotope.splittingatom.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-parameterpolicy,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=parameterpolicies,verbs=create;update,versions=v1alpha1,name=parameterpolicy.isotope.splittingatom.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-isotope-splittingatom-io-v1alpha1-platformsettings,mutating=false,failurePolicy=fail,sideEffects=None,groups=isotope.splittingatom.io,resources=platformsettings,verbs=create;update,versions=v1alpha1,name=platformsettings.isotope.splittingatom.io,admissionReviewVersions=v1

// maxCredentialName leaves room for a prefix in the 63 characters of a role's name.
const maxCredentialName = 58

// Register serves the checks from the manager's webhook server.
func (c *Check) Register(manager ctrl.Manager) error {
	return errors.Join(
		serve(manager, &v1alpha1.Project{}, validator[*v1alpha1.Project]{write: c.project, remove: c.deleteProject}),
		serve(manager, &v1alpha1.Database{}, validator[*v1alpha1.Database]{write: c.database, remove: c.deleteDatabase}),
		serve(manager, &v1alpha1.Credential{}, validator[*v1alpha1.Credential]{write: c.credential}),
		serve(manager, &v1alpha1.Backup{}, validator[*v1alpha1.Backup]{write: func(ctx context.Context, _, o *v1alpha1.Backup) error {
			return c.databaseExists(ctx, o, o.Spec.Database)
		}}),
		serve(manager, &v1alpha1.Restore{}, validator[*v1alpha1.Restore]{write: c.restore}),
		serve(manager, &v1alpha1.UpgradeCheck{}, validator[*v1alpha1.UpgradeCheck]{write: c.upgradeCheck}),
		serve(manager, &v1alpha1.ComputePreset{}, validator[*v1alpha1.ComputePreset]{write: c.preset, remove: c.deletePreset}),
		serve(manager, &v1alpha1.ObjectStore{}, validator[*v1alpha1.ObjectStore]{write: c.store, remove: c.deleteStore}),
		serve(manager, &v1alpha1.ParameterPolicy{}, validator[*v1alpha1.ParameterPolicy]{write: c.policy}),
		serve(manager, &v1alpha1.PlatformSettings{}, validator[*v1alpha1.PlatformSettings]{write: c.settings}),
	)
}

func serve[T runtime.Object](manager ctrl.Manager, kind T, v validator[T]) error {
	return ctrl.NewWebhookManagedBy(manager, kind).WithValidator(v).Complete()
}

// validator fits the checks of one kind to the library. before is nil on a create.
type validator[T runtime.Object] struct {
	write  func(ctx context.Context, before, after T) error
	remove func(ctx context.Context, object T) error
}

func (v validator[T]) ValidateCreate(ctx context.Context, object T) (admission.Warnings, error) {
	if v.write == nil {
		return nil, nil
	}
	var none T
	return nil, invalid.ToKubernetes(v.write(ctx, none, object))
}

func (v validator[T]) ValidateUpdate(ctx context.Context, before, after T) (admission.Warnings, error) {
	if v.write == nil {
		return nil, nil
	}
	return nil, invalid.ToKubernetes(v.write(ctx, before, after))
}

func (v validator[T]) ValidateDelete(ctx context.Context, object T) (admission.Warnings, error) {
	if v.remove == nil {
		return nil, nil
	}
	return nil, invalid.ToKubernetes(v.remove(ctx, object))
}

// projectOf finds the project whose namespace an object is in.
func (c *Check) projectOf(ctx context.Context, object client.Object) (*v1alpha1.Project, error) {
	var projects v1alpha1.ProjectList
	if err := c.Reader.List(ctx, &projects); err != nil {
		return nil, err
	}
	for i := range projects.Items {
		p := &projects.Items[i]
		if project.Namespace(p.Name) != object.GetNamespace() {
			continue
		}
		var namespace corev1.Namespace
		if err := c.Reader.Get(ctx, client.ObjectKey{Name: object.GetNamespace()}, &namespace); err != nil {
			return nil, err
		}
		if !project.Owns(p, &namespace) {
			break
		}
		if !p.DeletionTimestamp.IsZero() {
			return nil, invalid.At("metadata.namespace", "project %q is being deleted", p.Name)
		}
		return p, nil
	}
	return nil, invalid.At("metadata.namespace", "the namespace %q does not belong to a project; use the namespace that a project's status names", object.GetNamespace())
}

func (c *Check) database(ctx context.Context, before, db *v1alpha1.Database) error {
	// Labels, finalizers and the like. A database must stay changeable in these whatever has
	// become of what it refers to.
	if before != nil && equality.Semantic.DeepEqual(before.Spec, db.Spec) {
		return nil
	}
	if before != nil {
		if err := c.free(ctx, before); err != nil {
			return err
		}
	}
	if db.Spec.Storage.Sign() <= 0 {
		return invalid.At("spec.storage", "storage must be more than nothing, such as 10Gi")
	}
	if before != nil && db.Spec.Storage.Cmp(before.Spec.Storage) < 0 {
		return invalid.At("spec.storage", "storage cannot shrink: it is %s, and %s was requested", before.Spec.Storage.String(), db.Spec.Storage.String())
	}
	if limit := db.Spec.StorageGrowthLimit; limit != nil && limit.Cmp(db.Spec.Storage) < 0 {
		return invalid.At("spec.storageGrowthLimit", "storageGrowthLimit is %s, which is less than the storage of %s", limit.String(), db.Spec.Storage.String())
	}
	limits, err := c.Settings.Get(ctx)
	if err != nil {
		return err
	}
	if days, most := db.Spec.Backup.RetentionDays, *limits.MaxRetentionDays; days > most && (before == nil || days > before.Spec.Backup.RetentionDays) {
		return invalid.At("spec.backup.retentionDays", "backups can be kept for at most %d days here, and %d were requested", most, days)
	}
	if err := putOff(before, db); err != nil {
		return err
	}
	p, err := c.projectOf(ctx, db)
	if err != nil {
		return err
	}
	if before == nil {
		if err := c.nameFree(ctx, db); err != nil {
			return err
		}
		if err := c.storeWorks(ctx, p); err != nil {
			return err
		}
		if err := c.ownBackups(ctx, p, db); err != nil {
			return err
		}
	}
	e, err := c.Engines.For(db)
	if err != nil {
		return err
	}
	if err := e.Validate(ctx, c.Reader, before, db); err != nil {
		return err
	}
	return c.withinQuota(ctx, p, before, db)
}

// ended says whether the last operation of a database is over. Its own record says so a little
// before the database does, and whoever waited for that may go on.
func (c *Check) ended(ctx context.Context, db *v1alpha1.Database) (bool, error) {
	last := db.Status.LastOperation
	if last == nil || last.Name != operation.Change(db, db.Generation) || !db.DeletionTimestamp.IsZero() {
		return false, nil
	}
	var op v1alpha1.Operation
	err := c.Reader.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: last.Name}, &op)
	if apierrors.IsNotFound(err) {
		return true, nil // It is in the history by now.
	}
	return err == nil && operation.Finished(op.Status.Phase), err
}

// free refuses a change while another operation runs on the database (R-OPS-2).
func (c *Check) free(ctx context.Context, db *v1alpha1.Database) error {
	if busy := operation.Busy(db, time.Now()); busy != "" {
		if ended, err := c.ended(ctx, db); err != nil {
			return err
		} else if !ended {
			return &invalid.Busy{Message: busy}
		}
	}
	var backups v1alpha1.BackupList
	if err := c.Reader.List(ctx, &backups, client.InNamespace(db.Namespace)); err != nil {
		return err
	}
	for _, b := range backups.Items {
		if b.Spec.Database == db.Name && b.DeletionTimestamp.IsZero() && b.Status.Phase != v1alpha1.PhaseReady && b.Status.Phase != v1alpha1.PhaseFailed {
			return &invalid.Busy{Message: fmt.Sprintf("the backup %q of the database %q is still running, and only one operation runs at a time; try again when it has finished, or delete it", b.Name, db.Name)}
		}
	}
	return nil
}

// putOff refuses to put a minor upgrade off when there is none, or beyond the limit (R-UPG-2).
func putOff(before, db *v1alpha1.Database) error {
	until := db.Spec.UpgradeNotBefore
	if until == nil || before != nil && equality.Semantic.DeepEqual(before.Spec.UpgradeNotBefore, until) {
		return nil
	}
	if before == nil || before.Status.Upgrade == nil {
		return invalid.At("spec.upgradeNotBefore", "there is no upgrade for the database %q to put off", db.Name)
	}
	if limit := before.Status.Upgrade.DeferrableUntil; until.After(limit.Time) {
		return invalid.At("spec.upgradeNotBefore", "the upgrade of the database %q can be put off until %s, and %s was requested", db.Name, limit.UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339))
	}
	return nil
}

// nameFree refuses the name of a deleted database until its backups have expired (R-LIFE-4).
func (c *Check) nameFree(ctx context.Context, db *v1alpha1.Database) error {
	var d v1alpha1.DeletedDatabase
	if err := c.Reader.Get(ctx, client.ObjectKeyFromObject(db), &d); err != nil {
		return client.IgnoreNotFound(err)
	}
	return invalid.At("metadata.name", "the name %q belongs to a database that was deleted on %s and can still be restored; it is free again on %s. Choose another name", db.Name,
		d.Spec.DeletedAt.UTC().Format(time.DateOnly), d.Spec.ExpiresAt.UTC().Format(time.DateOnly+" 15:04 MST"))
}

// deleteDatabase refuses while the database is protected (R-LIFE-3).
func (c *Check) deleteDatabase(_ context.Context, db *v1alpha1.Database) error {
	if db.Spec.Protected() {
		return invalid.At("spec.deletionProtection", "deletion protection is on for the database %q; turn it off first", db.Name)
	}
	return nil
}

// storeWorks refuses a database that could not be backed up (R-BKP-3).
func (c *Check) storeWorks(ctx context.Context, p *v1alpha1.Project) error {
	if p.Spec.ObjectStore == "" {
		return invalid.At("metadata.namespace", "project %q has no object store for backups, and every database is backed up; a platform administrator can give it one", p.Name)
	}
	var store v1alpha1.ObjectStore
	err := c.Reader.Get(ctx, client.ObjectKey{Name: p.Spec.ObjectStore}, &store)
	if err == nil && store.Status.Phase == "" {
		return &invalid.Busy{Message: fmt.Sprintf("the object store %q of project %q was registered a moment ago and is still being tested; try again in a few seconds", store.Name, p.Name)}
	}
	if apierrors.IsNotFound(err) || err == nil && store.Status.Phase != v1alpha1.PhaseReady {
		return invalid.At("metadata.namespace", "the object store %q of project %q is not working, and every database is backed up; a platform administrator can check it", p.Spec.ObjectStore, p.Name)
	}
	return err
}

func (c *Check) withinQuota(ctx context.Context, p *v1alpha1.Project, before, db *v1alpha1.Database) error {
	use := func(db *v1alpha1.Database) (project.Amounts, error) {
		var preset v1alpha1.ComputePreset
		err := c.Reader.Get(ctx, client.ObjectKey{Name: db.Spec.Preset}, &preset)
		return project.Use(db, &preset), err
	}
	after, err := use(db)
	if apierrors.IsNotFound(err) {
		var presets v1alpha1.ComputePresetList
		if err := c.Reader.List(ctx, &presets); err != nil {
			return err
		}
		names := make([]string, len(presets.Items))
		for i, p := range presets.Items {
			names[i] = p.Name
		}
		return invalid.At("spec.preset", "there is no compute preset %q; the presets are: %s", db.Spec.Preset, strings.Join(names, ", "))
	}
	if err != nil {
		return err
	}
	var was project.Amounts
	if before != nil {
		if was, err = use(before); err != nil {
			return err
		}
	}
	others, err := project.Used(ctx, c.Reader, p.Name, db.Name)
	if err != nil {
		return err
	}
	inForce, err := c.Settings.Get(ctx)
	if err != nil {
		return err
	}
	if over := project.Exceeds(project.Effective(p.Spec.Quota, inForce.DefaultQuota), others, was, after); over != "" {
		return invalid.At("spec", "project %q does not have enough quota left: %s", p.Name, over)
	}
	return nil
}

// databaseExists checks what a resource refers to in its own project.
func (c *Check) databaseExists(ctx context.Context, object client.Object, name string) error {
	p, err := c.projectOf(ctx, object)
	if err != nil {
		return err
	}
	var db v1alpha1.Database
	err = c.Reader.Get(ctx, client.ObjectKey{Namespace: object.GetNamespace(), Name: name}, &db)
	if apierrors.IsNotFound(err) || err == nil && !db.DeletionTimestamp.IsZero() {
		return invalid.At("spec.database", "project %q has no database %q", p.Name, name)
	}
	return err
}

// credential checks that its consumer can be given one (R-CONN-4).
func (c *Check) credential(ctx context.Context, before, o *v1alpha1.Credential) error {
	if before != nil {
		if o.Spec.Person != nil && o.Spec.Rotation != before.Spec.Rotation {
			return invalid.At("spec.rotation", "the credential %q is a person's, who is shown the password once; issue another instead", o.Name)
		}
		return nil // The rest cannot change.
	}
	if len(o.Name) > maxCredentialName {
		return invalid.At("metadata.name", "the name of a credential has at most %d characters, because it is part of a name in the database", maxCredentialName)
	}
	if err := c.databaseExists(ctx, o, o.Spec.Database); err != nil {
		return err
	}
	if person := o.Spec.Person; person != nil {
		limits, err := c.Settings.Get(ctx)
		if err != nil {
			return err
		}
		most, what := int(*limits.MaxCredentialHours), "a person's"
		if o.Spec.Access == v1alpha1.AccessSuperuser {
			most, what = min(most, v1alpha1.MaxSuperuserHours), "a superuser"
		}
		// A minute for clocks that differ.
		if left := time.Until(person.ExpiresAt.Time); left <= 0 || left > time.Duration(most)*time.Hour+time.Minute {
			return invalid.At("spec.person.expiresAt", "%s credential ends within %d hours from now; %s is not in that time", what, most, person.ExpiresAt.UTC().Format(time.RFC3339))
		}
		return nil
	}
	target := o.Spec.Application
	var namespace corev1.Namespace
	if err := c.Reader.Get(ctx, client.ObjectKey{Name: target.Namespace}, &namespace); client.IgnoreNotFound(err) != nil {
		return err
	}
	if !project.Accepts(&namespace) {
		var all corev1.NamespaceList
		if err := c.Reader.List(ctx, &all, client.MatchingLabels{project.LabelAccepts: "true"}); err != nil {
			return err
		}
		var names []string
		for i := range all.Items {
			if project.Accepts(&all.Items[i]) {
				names = append(names, all.Items[i].Name)
			}
		}
		return invalid.At("spec.application.namespace", "the namespace %q does not accept credentials; those that do are: %s. A platform administrator can admit another", target.Namespace, cmp.Or(strings.Join(names, ", "), "none"))
	}
	err := c.Reader.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: target.SecretName}, &corev1.Secret{})
	if err == nil {
		return invalid.At("spec.application.secretName", "the namespace %q already has a Secret %q; give another name", target.Namespace, target.SecretName)
	}
	return client.IgnoreNotFound(err)
}

// restore checks the target only. The source may be a database that was deleted. What the new
// one takes from the quota is checked when it is created.
func (c *Check) restore(ctx context.Context, before, r *v1alpha1.Restore) error {
	if before != nil && equality.Semantic.DeepEqual(before.Spec, r.Spec) {
		return nil
	}
	p, err := c.projectOf(ctx, r)
	if err != nil {
		return err
	}
	name := r.Spec.Target.Name
	if err := c.Reader.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: name}, &v1alpha1.Database{}); err == nil {
		return invalid.At("spec.target.name", "project %q already has a database %q; a restore makes a new one, so give another name", p.Name, name)
	} else if client.IgnoreNotFound(err) != nil {
		return err
	}
	if err := c.storeWorks(ctx, p); err != nil {
		return err
	}
	store, err := c.storeOf(ctx, p)
	if err != nil {
		return err
	}
	plan, err := restore.For(ctx, c.Reader, c.Engines, store, r, time.Now())
	if err != nil {
		return err
	}
	// The same checks as for any new database, before anything is made.
	return c.database(ctx, nil, plan.Target)
}

// upgradeCheck refuses a second rehearsal beside the first, which would take the quota twice.
func (c *Check) upgradeCheck(ctx context.Context, before, u *v1alpha1.UpgradeCheck) error {
	if before != nil {
		return nil // Its spec cannot change.
	}
	if err := c.databaseExists(ctx, u, u.Spec.Database); err != nil || !u.Spec.Rehearse {
		return err
	}
	var all v1alpha1.UpgradeCheckList
	if err := c.Reader.List(ctx, &all, client.InNamespace(u.Namespace)); err != nil {
		return err
	}
	for _, other := range all.Items {
		if s := other.Status.Phase; other.Spec.Rehearse && other.Spec.Database == u.Spec.Database && s != v1alpha1.PhaseReady && s != v1alpha1.PhaseFailed {
			return &invalid.Busy{Message: fmt.Sprintf("an upgrade of the database %q is being rehearsed already; try again when that is over", u.Spec.Database)}
		}
	}
	return nil
}

func (c *Check) storeOf(ctx context.Context, p *v1alpha1.Project) (engine.Store, error) {
	var store v1alpha1.ObjectStore
	err := c.Reader.Get(ctx, client.ObjectKey{Name: p.Spec.ObjectStore}, &store)
	return engine.Store{Project: p.Name, Spec: store.Spec}, err
}

// ownBackups refuses to make a database from the backups of another project.
func (c *Check) ownBackups(ctx context.Context, p *v1alpha1.Project, db *v1alpha1.Database) error {
	if db.Spec.Origin == nil {
		return nil
	}
	store, err := c.storeOf(ctx, p)
	if err != nil {
		return err
	}
	folder, name, found := strings.Cut(db.Spec.Origin.Path, objectstore.Path(store.Spec.Prefix, p.Name)+"/")
	if folder != "" || !found || name == "" || strings.Contains(name, "/") {
		return invalid.At("spec.origin.path", "%q is not a folder with backups of project %q", db.Spec.Origin.Path, p.Name)
	}
	return nil
}

func (c *Check) preset(_ context.Context, before, p *v1alpha1.ComputePreset) error {
	if before != nil && equality.Semantic.DeepEqual(before.Spec, p.Spec) {
		return nil
	}
	s := p.Spec
	if s.CPU.Sign() <= 0 || s.Memory.Sign() <= 0 || s.Postgres.SharedBuffers.Sign() <= 0 || s.Postgres.EffectiveCacheSize.Sign() <= 0 ||
		s.Postgres.WorkMem.Sign() <= 0 || s.Postgres.MaintenanceWorkMem.Sign() <= 0 {
		return invalid.At("spec", "every amount of a compute preset must be more than nothing")
	}
	if s.Postgres.SharedBuffers.Cmp(s.Memory) >= 0 {
		return invalid.At("spec.postgres.sharedBuffers", "sharedBuffers is %s, which has to be less than the memory of %s", s.Postgres.SharedBuffers.String(), s.Memory.String())
	}
	return nil
}

func (c *Check) policy(_ context.Context, before, p *v1alpha1.ParameterPolicy) error {
	if before != nil && equality.Semantic.DeepEqual(before.Spec, p.Spec) {
		return nil
	}
	for _, e := range c.Engines.All() {
		if err := e.CheckPolicy(p); err != nil {
			return err
		}
	}
	return nil
}

func (c *Check) deletePreset(ctx context.Context, p *v1alpha1.ComputePreset) error {
	var databases v1alpha1.DatabaseList
	if err := c.Reader.List(ctx, &databases); err != nil {
		return err
	}
	for _, db := range databases.Items {
		if db.Spec.Preset == p.Name {
			return invalid.At("metadata.name", "the compute preset %q is in use, by database %q in %q among others; give those another preset first", p.Name, db.Name, db.Namespace)
		}
	}
	return nil
}

// store refuses to move a store away from the backups that are in it.
func (c *Check) store(ctx context.Context, before, s *v1alpha1.ObjectStore) error {
	if before == nil || before.Spec.Bucket == s.Spec.Bucket && before.Spec.Prefix == s.Spec.Prefix {
		return nil
	}
	user, err := c.userOf(ctx, s)
	if err != nil || user == "" {
		return err
	}
	return invalid.At("spec.bucket", "the bucket and prefix of the object store %q cannot change while project %q uses it, because its backups are there; register another object store instead", s.Name, user)
}

func (c *Check) deleteStore(ctx context.Context, s *v1alpha1.ObjectStore) error {
	user, err := c.userOf(ctx, s)
	if err != nil || user == "" {
		return err
	}
	return invalid.At("metadata.name", "the object store %q is in use by project %q; give the project another one first", s.Name, user)
}

// userOf names a project that uses the store, or nothing.
func (c *Check) userOf(ctx context.Context, s *v1alpha1.ObjectStore) (string, error) {
	var projects v1alpha1.ProjectList
	if err := c.Reader.List(ctx, &projects); err != nil {
		return "", err
	}
	for _, p := range projects.Items {
		if p.Spec.ObjectStore == s.Name {
			return p.Name, nil
		}
	}
	return "", nil
}

// settings checks what the resource definition cannot: what is left out counts too.
func (c *Check) settings(_ context.Context, before, s *v1alpha1.PlatformSettings) error {
	if before != nil && equality.Semantic.DeepEqual(before.Spec, s.Spec) {
		return nil
	}
	if err := checkQuota("spec.defaultQuota", s.Spec.DefaultQuota); err != nil {
		return err
	}
	inForce := settings.Fill(s.Spec, c.Settings.Defaults)
	if usual, most := *inForce.CredentialHours, *inForce.MaxCredentialHours; usual > most {
		return invalid.At("spec.credentialHours", "a person's credential lasts %d hours when they do not say, which is more than the most of %d hours; lower the first or raise the second", usual, most)
	}
	return nil
}
