// Package engine is the seam between Isotope and the software that runs a database.
// Everything that knows about Postgres or CloudNativePG is behind Engine, in a package
// only the binaries import. There is no plugin system: an engine is compiled in.
package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/objectstore"
)

// Observed is what an engine says about a database after it has done what it can for now.
type Observed struct {
	Phase           v1alpha1.Phase
	Reason, Message string
	// Lasting is set with a Failed phase that waiting does not change.
	Lasting bool
	// Version running, such as "18.4".
	Version string
	// Instances that should run, and that are ready.
	Instances, ReadyInstances int32
	// StorageFull is set when the database does not run because its storage is full.
	StorageFull bool
	// Endpoints of the database. Those inside the cluster never change (S4).
	Endpoints *v1alpha1.Endpoints
	// Recovery says how well it is backed up, or is nil when that could not be found out now.
	Recovery *v1alpha1.RecoveryStatus
	// Backups says whether they work, or is nil when that is not known.
	Backups *Backups
	// Upgrade is the minor upgrade that a running database could have, or nil.
	Upgrade *Upgrade
	// MajorUpgrade is the last upgrade to another major version, or the one that is running. While
	// Version is not of the major version in the spec, the database does not run that yet. If the
	// operation fails then, the spec has to go back.
	MajorUpgrade *v1alpha1.MajorUpgradeStatus
}

// Backups are well, or in trouble for a Reason, in one word, and with a Message for people.
type Backups struct{ Reason, Message string }

// Store is where a project's backups go. In the project's namespace, its keys are in the
// Secret project.StoreSecret.
type Store struct {
	Project  string
	Spec     v1alpha1.ObjectStoreSpec
	Contents objectstore.Store
}

// ObservedBackup is what an engine says about a named backup.
type ObservedBackup struct {
	Phase           v1alpha1.Phase
	Reason, Message string
	// The rest is there once the backup is complete.
	Path, ID, Version string
	Size              *resource.Quantity
	CompletedAt       *metav1.Time
}

// Connection is what a consumer needs to connect. It holds a password.
type Connection struct {
	Host, Port, Database, User, Password, URI string
	// Where to read only, when there are read replicas.
	ReadOnlyHost, ReadOnlyURI string
	// Where to connect from outside the cluster, when that is on.
	ExternalHost, ExternalPort, ExternalURI string
}

// Login is a role of a credential as it has to be. It holds no password.
type Login struct {
	Role   string
	Access v1alpha1.Access
	// Verifier can check the password.
	Verifier string
	// ValidUntil is when it ends, or nil.
	ValidUntil *time.Time
}

// Upgrade is a published version that a database does not run yet. Release tells it from others
// of the same version.
type Upgrade struct{ Version, Release string }

// Engine runs databases of one kind. The controller tickets add to it.
type Engine interface {
	// Name is the value of a Database's engine field.
	Name() v1alpha1.EngineName
	// AddToScheme registers the resources the engine creates.
	AddToScheme(*runtime.Scheme) error
	// Owns lists the kinds the engine creates for a database, for the controller to watch.
	Owns() []client.Object
	// Defaults are the resources of the platform administrator that a new installation starts
	// with, a list for each kind.
	Defaults() []client.ObjectList
	// Validate refuses what the engine could not run, against what the administrator has
	// published. before is nil for a new database. What a database has already is not refused,
	// even if it is no longer on offer.
	Validate(ctx context.Context, reader client.Reader, before, after *v1alpha1.Database) error
	// CheckPolicy refuses a parameter policy that would let a database be given what the engine
	// cannot run with.
	CheckPolicy(policy *v1alpha1.ParameterPolicy) error
	// Restarts says why a change that Validate accepts restarts the database, a reason each, or
	// nothing when it does not. A stopped database does not restart.
	Restarts(ctx context.Context, reader client.Reader, before, after *v1alpha1.Database) ([]string, error)
	// CheckUpgrade says what stands in the way of an upgrade to another major version. It changes
	// nothing.
	CheckUpgrade(ctx context.Context, c client.Client, database *v1alpha1.Database, version string) ([]string, error)
	// Reconcile makes the database what its spec says, as far as is possible now, and says how
	// far that is. Something wrong that a person has to put right is a Failed phase and not an
	// error. Pods that only a new version of Isotope or of what it runs on would make otherwise are
	// replaced with renew, and left alone without.
	Reconcile(ctx context.Context, c client.Client, database *v1alpha1.Database, preset v1alpha1.ComputePresetSpec, store Store, renew bool) (Observed, error)
	// Guard has only these namespaces get to a database over the network, besides what manages and
	// scrapes it. A new database is closed until then.
	Guard(ctx context.Context, c client.Client, database *v1alpha1.Database, admitted []string) error
	// StorageUsed is how many bytes of its storage a running database uses.
	StorageUsed(ctx context.Context, c client.Client, database *v1alpha1.Database) (int64, error)
	// Series are what Prometheus knows about a database, once it scrapes it.
	Series(database *v1alpha1.Database, preset v1alpha1.ComputePresetSpec) []Series
	// TopQueries are the statements that a running database spent the most on.
	TopQueries(ctx context.Context, c client.Client, database *v1alpha1.Database, order QueryOrder, limit int) (TopQueries, error)
	// Logs are the latest lines of a database's log, the oldest first.
	Logs(ctx context.Context, c client.Client, database *v1alpha1.Database, which LogQuery) ([]LogLine, error)
	// Reads is what somebody needs to be allowed in the database's namespace for TopQueries and
	// Logs.
	Reads(database *v1alpha1.Database) []rbacv1.PolicyRule
	// Run runs one statement that a person wrote. What is wrong with the statement is a *SQLError.
	Run(ctx context.Context, c client.Client, database *v1alpha1.Database, statement Statement) (Result, error)
	// Redact takes passwords out of a statement, to keep a record of it.
	Redact(statement string) string
	// Tables are what somebody with read-only access finds in a database: all, or those of a schema
	// or a name.
	Tables(ctx context.Context, c client.Client, database *v1alpha1.Database, schema, name string, limit int) ([]Table, error)
	// Role is the name that a credential has in the database.
	Role(credential string) string
	// Verifier makes from a password what the database keeps of it.
	Verifier(password string) (string, error)
	// Connection is how a role connects. It takes nothing but what is given.
	Connection(database *v1alpha1.Database, role, password string) Connection
	// Certificate is the authority to check the database's endpoints with.
	Certificate(ctx context.Context, c client.Client, database *v1alpha1.Database) ([]byte, error)
	// Grant makes the role of a credential what it has to be, as often as it is asked.
	Grant(ctx context.Context, c client.Client, database *v1alpha1.Database, login Login) error
	// Revoke ends the sessions of a role and removes it, and leaves what it made to the owner.
	Revoke(ctx context.Context, c client.Client, database *v1alpha1.Database, role string) error
	// BackupPath is the folder in the store that the backups of a database are in. Each major version
	// that a database runs has a folder of its own.
	BackupPath(database *v1alpha1.Database, store Store) string
	// Preserve sees that a database that is to be deleted can be restored as it last was, and
	// stops it for that. It says what it waits for, or nothing when that is done, and what the
	// database can be restored to, or nil when there never was anything in it.
	Preserve(ctx context.Context, c client.Client, database *v1alpha1.Database, store Store) (*v1alpha1.RecoveryStatus, string, error)
	// Mark sees that a running database can be restored to the time it returns, and with archived,
	// that everything up to then is in the store.
	Mark(ctx context.Context, c client.Client, database *v1alpha1.Database, archived bool) (time.Time, error)
	// Expire removes the backups in a folder of a database that is gone, except some.
	Expire(ctx context.Context, store Store, path string, except []string) error
	// Delete ends a database, and says whether nothing of it runs any more. Its backups stay.
	Delete(ctx context.Context, c client.Client, database *v1alpha1.Database) (bool, error)
	// Backup takes a named backup, exempts it from retention, and says how far it is. It is asked
	// again until the backup is Ready or Failed.
	Backup(ctx context.Context, c client.Client, database *v1alpha1.Database, backup *v1alpha1.Backup, store Store) (ObservedBackup, error)
	// DeleteBackup gives a named backup up. With inUse, the other backups of its database are still
	// kept, and it goes with those of its age.
	DeleteBackup(ctx context.Context, backup *v1alpha1.Backup, store Store, inUse bool) error
}

// Set is the engines of a binary.
type Set struct{ engines []Engine }

// NewSet returns the set of the given engines.
func NewSet(engines ...Engine) Set { return Set{engines} }

// All returns every engine.
func (s Set) All() []Engine { return slices.Clone(s.engines) }

// For returns the engine that runs a database.
func (s Set) For(database *v1alpha1.Database) (Engine, error) { return s.Named(database.Spec.Engine) }

// Named returns the engine of that name.
func (s Set) Named(name v1alpha1.EngineName) (Engine, error) {
	names := make([]string, 0, len(s.engines))
	for _, e := range s.engines {
		if e.Name() == name {
			return e, nil
		}
		names = append(names, string(e.Name()))
	}
	return nil, fmt.Errorf("no engine %q; the engines are: %s", name, strings.Join(names, ", "))
}
