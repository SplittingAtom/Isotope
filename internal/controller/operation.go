package controller

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/operation"
	"github.com/splittingatom/isotope/internal/project"
	"github.com/splittingatom/isotope/internal/settings"
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=operations,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=operations/status,verbs=update;patch
// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=operations/finalizers,verbs=update

const (
	// historyFinalizer keeps an operation until the history database has it.
	historyFinalizer = "isotope.splittingatom.io/history"
	// defaultSettle is how long a changed database has to look right before the change counts as
	// made. The operator does not say which version of a cluster its status is about, and for a
	// moment after a change it still says that all is well.
	defaultSettle = 15 * time.Second
	// failsAfter is how long a database has to have failed before its operation has. Before that
	// it may be a hiccup.
	failsAfter = 5 * time.Minute
	// defaultPasses is how long a failure is not spoken of, as it may pass by itself.
	defaultPasses = 30 * time.Second
	// lingers is how long a finished operation stays. What it is about hears of its end a moment
	// later, and would make it again if it were gone by then.
	lingers = 5 * time.Second

	conditionSettled = "Settled"
	conditionFailing = "Failing"
)

// operations records them. It reads without a cache, because it has often written the same one
// a moment ago.
type operations struct {
	client.Client
	live   client.Reader
	settle time.Duration
	passes time.Duration
	// kept is whether there is a history database to copy them to.
	kept bool
}

// record creates an operation unless it is there, and changes its status. It returns the
// operation as the resource shows it.
func (r operations) record(ctx context.Context, namespace, name, database string, request operation.Request, change func(*v1alpha1.OperationStatus)) (*v1alpha1.LastOperation, error) {
	var op v1alpha1.Operation
	err := r.live.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &op)
	if apierrors.IsNotFound(err) {
		op = v1alpha1.Operation{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: map[string]string{operation.LabelDatabase: database}},
			Spec: v1alpha1.OperationSpec{Database: database, Type: request.Type, Requester: request.Requester}}
		if r.kept {
			controllerutil.AddFinalizer(&op, historyFinalizer)
		}
		err = r.Create(ctx, &op)
	}
	if err != nil {
		return nil, err
	}
	before := op.Status.DeepCopy()
	if !operation.Finished(op.Status.Phase) {
		change(&op.Status)
	}
	s := &op.Status
	last := &v1alpha1.LastOperation{Name: op.Name, Type: op.Spec.Type, Phase: s.Phase, Message: s.Message, StartedAt: s.StartedAt, FinishedAt: s.FinishedAt}
	s.LastOperation, s.ObservedGeneration = last, op.Generation
	if !equality.Semantic.DeepEqual(*before, *s) {
		err = r.Status().Update(ctx, &op)
	}
	return last, err
}

// step goes on to a step, or stays in it.
func step(s *v1alpha1.OperationStatus, name, message string) {
	now := metav1.Now()
	s.Phase, s.Message = v1alpha1.OperationRunning, message
	if s.StartedAt == nil {
		s.StartedAt = &now
	}
	at := -1
	for i := range s.Steps {
		if s.Steps[i].Name == name {
			at = i
		} else if !operation.Finished(s.Steps[i].Phase) {
			s.Steps[i].Phase, s.Steps[i].FinishedAt = v1alpha1.OperationSucceeded, &now
		}
	}
	if at < 0 {
		s.Steps = append(s.Steps, v1alpha1.OperationStep{Name: name, StartedAt: &now})
		at = len(s.Steps) - 1
	}
	s.Steps[at].Phase, s.Steps[at].Message, s.Steps[at].FinishedAt = v1alpha1.OperationRunning, message, nil
}

// unsettled is for a failure that has only just been seen. While a database is made or changed,
// several come and go by themselves, such as a volume that is not there yet, and whoever follows
// the operation takes them for real. The step it is in goes on.
func unsettled(s *v1alpha1.OperationStatus, seen *engine.Observed, creating bool) {
	running := func(o v1alpha1.OperationStep) bool { return !operation.Finished(o.Phase) }
	if !slices.ContainsFunc(s.Steps, running) {
		step(s, "Starting", "Waiting for Kubernetes to make what the database needs.")
	}
	if creating { // Any other can be changed back at once, which takes a failed one.
		seen.Phase, seen.Reason, seen.Message = v1alpha1.PhasePending, s.Steps[slices.IndexFunc(s.Steps, running)].Name, s.Message
	}
}

// finish ends an operation with the step it is in.
func finish(s *v1alpha1.OperationStatus, phase v1alpha1.OperationPhase, message string) {
	now := metav1.Now()
	if s.StartedAt == nil {
		s.StartedAt = &now
	}
	s.Phase, s.Message, s.FinishedAt = phase, message, &now
	for i := range s.Steps {
		if !operation.Finished(s.Steps[i].Phase) {
			s.Steps[i].Phase, s.Steps[i].FinishedAt = phase, &now
		}
	}
}

// since says how long something has been so.
func since(s *v1alpha1.OperationStatus, condition string, so bool) time.Duration {
	status := metav1.ConditionFalse
	if so {
		status = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&s.Conditions, metav1.Condition{Type: condition, Status: status, Reason: condition})
	if !so {
		return 0
	}
	return time.Since(meta.FindStatusCondition(s.Conditions, condition).LastTransitionTime.Time)
}

// supersede ends the operation a database was in.
func (r operations) supersede(ctx context.Context, db *v1alpha1.Database, message string) error {
	last := db.Status.LastOperation
	if last == nil || operation.Finished(last.Phase) {
		return nil
	}
	var op v1alpha1.Operation
	if err := r.live.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: last.Name}, &op); err != nil {
		return client.IgnoreNotFound(err)
	}
	_, err := r.record(ctx, db.Namespace, last.Name, db.Name, operation.Request{}, func(s *v1alpha1.OperationStatus) { finish(s, v1alpha1.OperationFailed, message) })
	return err
}

// follow records how far the change of a database is. While it is not done, a database that
// looks ready is changing.
func (r operations) follow(ctx context.Context, db *v1alpha1.Database, seen *engine.Observed) error {
	name, last := operation.Change(db, db.Generation), db.Status.LastOperation
	if last != nil && last.Name == name && operation.Finished(last.Phase) {
		return nil
	}
	if last != nil && last.Name != name {
		if err := r.supersede(ctx, db, "Another change replaced this one before it was finished."); err != nil {
			return err
		}
	}
	kind := v1alpha1.OperationUpdate
	if db.Generation == 1 {
		kind = v1alpha1.OperationCreate
	} else if operation.Between(db) {
		kind = v1alpha1.OperationMajorUpgrade
	}
	last, err := r.record(ctx, db.Namespace, name, db.Name, operation.RequestOf(db, name, db.Generation == 1, kind), func(s *v1alpha1.OperationStatus) {
		looksRight, failing := seen.Phase == v1alpha1.PhaseReady, seen.Phase == v1alpha1.PhaseFailed
		rightFor, failingFor := since(s, conditionSettled, looksRight), since(s, conditionFailing, failing)
		switch {
		case seen.Phase == v1alpha1.PhaseStopped, looksRight && (db.Generation == 1 || rightFor >= r.settle):
			finish(s, v1alpha1.OperationSucceeded, seen.Message)
		case looksRight:
			step(s, "Checking", "The change is made, and is being checked.")
		case failing && (seen.Lasting || failingFor >= failsAfter):
			finish(s, v1alpha1.OperationFailed, seen.Message)
		case failing && !seen.StorageFull && failingFor < r.passes: // Full storage does not pass.
			unsettled(s, seen, db.Generation == 1)
		default:
			step(s, seen.Reason, seen.Message)
		}
	})
	if err != nil {
		return err
	}
	db.Status.LastOperation = last
	if seen.Phase == v1alpha1.PhaseReady && !operation.Finished(last.Phase) {
		seen.Phase, seen.Reason, seen.Message = v1alpha1.PhaseChanging, "Checking", last.Message
	}
	return nil
}

// History keeps finished operations and audit entries. history.Store is one.
type History interface {
	SaveOperation(ctx context.Context, o history.Operation) error
	Prune(ctx context.Context, audit, operations, statements time.Time) error
	SaveUsage(ctx context.Context, now time.Time, u history.Usage) error
	SaveBackupStorage(ctx context.Context, b history.BackupStorage) error
	KeepBackupStorage(ctx context.Context, projects []string) error
}

// keeper copies finished operations to the history database and removes them here.
type keeper struct {
	client.Client
	history History
	// log gets each as a line, when it is set.
	log *slog.Logger
}

func (r *keeper) setup(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.Operation{}).Complete(r)
}

// Reconcile copies one operation, once it is finished.
func (r *keeper) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	var op v1alpha1.Operation
	if err := r.Get(ctx, request.NamespacedName, &op); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !controllerutil.ContainsFinalizer(&op, historyFinalizer) {
		return ctrl.Result{}, nil
	}
	if !operation.Finished(op.Status.Phase) {
		if op.DeletionTimestamp.IsZero() {
			return ctrl.Result{}, nil
		}
		finish(&op.Status, v1alpha1.OperationFailed, "The record was deleted before the operation was finished.")
	}
	at := func(t *metav1.Time) *time.Time {
		if t == nil {
			return nil
		}
		return &t.Time
	}
	inProject := strings.TrimPrefix(op.Namespace, project.Namespace(""))
	if err := r.history.SaveOperation(ctx, history.Operation{Name: op.Name, Project: inProject, Database: op.Spec.Database, Type: op.Spec.Type, Requester: op.Spec.Requester,
		Phase: op.Status.Phase, Message: op.Status.Message, Steps: op.Status.Steps, StartedAt: at(op.Status.StartedAt), Finish: at(op.Status.FinishedAt)}); err != nil {
		return ctrl.Result{}, err
	}
	if op.DeletionTimestamp.IsZero() {
		if wait := lingers - time.Since(op.Status.FinishedAt.Time); wait > 0 {
			return ctrl.Result{RequeueAfter: wait}, nil
		}
		if known, err := r.known(ctx, &op); err != nil || !known {
			return ctrl.Result{RequeueAfter: lingers}, err
		}
	}
	if r.log != nil && op.DeletionTimestamp.IsZero() {
		by := op.Spec.Requester
		r.log.InfoContext(ctx, "operation finished", "record", "operation", "operation", op.Name, "project", inProject, "database", op.Spec.Database, "type", op.Spec.Type, "phase", op.Status.Phase,
			"message", op.Status.Message, "requester_kind", by.Kind, "requester_id", by.ID, "requester", by.Name, "agent", by.Agent, "started_at", op.Status.StartedAt, "finished_at", op.Status.FinishedAt)
	}
	if op.DeletionTimestamp.IsZero() {
		if err := r.Delete(ctx, &op, client.Preconditions{UID: &op.UID}); err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
		return ctrl.Result{}, nil // The delete brings it back here, to let it go.
	}
	controllerutil.RemoveFinalizer(&op, historyFinalizer)
	err := r.Update(ctx, &op)
	if apierrors.IsConflict(err) {
		return ctrl.Result{RequeueAfter: conflictRetry}, nil
	}
	return ctrl.Result{}, client.IgnoreNotFound(err)
}

// known says whether the database has the end of its latest operation in its status.
func (r *keeper) known(ctx context.Context, op *v1alpha1.Operation) (bool, error) {
	var db v1alpha1.Database
	if err := r.Get(ctx, client.ObjectKey{Namespace: op.Namespace, Name: op.Spec.Database}, &db); err != nil {
		return true, client.IgnoreNotFound(err)
	}
	last := db.Status.LastOperation
	return !db.DeletionTimestamp.IsZero() || op.Name != operation.Change(&db, db.Generation) || last != nil && last.Name == op.Name && operation.Finished(last.Phase), nil
}

// pruner removes records that are older than the administrator keeps them.
type pruner struct {
	history  History
	settings settings.Source
	log      *slog.Logger
}

const pruneEvery = time.Hour

// Start runs until ctx ends.
func (p *pruner) Start(ctx context.Context) error {
	for {
		now := time.Now()
		// Nothing is removed while it is not known how long to keep it.
		limits, err := p.settings.Get(ctx)
		if err == nil {
			err = p.history.Prune(ctx, now.AddDate(0, 0, -int(*limits.KeepAuditDays)), now.AddDate(0, 0, -int(*limits.KeepOperationsDays)), now.AddDate(0, 0, -int(*limits.KeepStatementsDays)))
		}
		if err != nil && ctx.Err() == nil {
			p.log.WarnContext(ctx, "old records could not be removed; it is tried again in an hour", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pruneEvery):
		}
	}
}
