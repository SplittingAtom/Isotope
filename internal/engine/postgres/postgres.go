// Package postgres runs Postgres databases with CloudNativePG. It is the only package that
// knows either. The rest of Isotope uses it as an engine.Engine.
package postgres

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/jackc/pgx/v5"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/apply"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/invalid"
)

const (
	// policyName is the one ParameterPolicy that applies.
	policyName = "default"
	// catalogName is the one catalog databases are served from.
	catalogName = "default"
	// versionAnnotation says which published version a cluster runs, since an image need not.
	versionAnnotation = "isotope.splittingatom.io/version"
	// hibernationAnnotation has the operator remove the pods and keep the volumes.
	hibernationAnnotation = "cnpg.io/hibernation"
	// priorityClass is on every database pod and nothing else; the project's compute quota
	// counts by it.
	priorityClass = "isotope-database"

	flavorVector     = "vector"
	extensionVector  = "vector"
	highlyAvailable  = "highly-available"
	vectorWorkMemory = 4 // times the preset's, for building vector indexes
)

// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=clusters;databases;poolers;databaseroles,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch

type postgres struct {
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	open func(ctx context.Context, c client.Client, db *v1alpha1.Database, address string) (*pgx.Conn, error)
	// login logs in as somebody else.
	login func(ctx context.Context, c client.Client, db *v1alpha1.Database, user, password string, configure func(*pgx.ConnConfig)) (*pgx.Conn, error)
	// logs reads the log of a container, or is nil.
	logs LogReader
	// monitored is whether to have Prometheus scrape every database.
	monitored bool
	// external is how databases are reached from outside, if at all.
	external External
	// namespaces that get to every database.
	namespaces Namespaces
}

// Option changes how the engine and its databases are reached.
type Option func(*postgres)

// WithDialer reaches the addresses inside the cluster in another way, for tests outside it.
func WithDialer(dial func(ctx context.Context, network, address string) (net.Conn, error)) Option {
	return func(p *postgres) { p.dial = dial }
}

// WithConnection logs in as Isotope's role in another way, at an address or at the primary.
func WithConnection(open func(ctx context.Context, c client.Client, db *v1alpha1.Database, address string) (*pgx.Conn, error)) Option {
	return func(p *postgres) { p.open = open }
}

// WithLogin logs in as another role than Isotope's in another way.
func WithLogin(login func(ctx context.Context, c client.Client, db *v1alpha1.Database, user, password string, configure func(*pgx.ConnConfig)) (*pgx.Conn, error)) Option {
	return func(p *postgres) { p.login = login }
}

// LogReader reads the log of a container.
type LogReader func(ctx context.Context, namespace, pod string, options *corev1.PodLogOptions) (string, error)

// WithLogs lets the engine read the logs of databases, and say why an upgrade failed in the words
// of Postgres.
func WithLogs(read LogReader) Option {
	return func(p *postgres) { p.logs = read }
}

// WithMonitoring has Prometheus scrape every database. The cluster needs the resource types of the
// Prometheus Operator for it.
func WithMonitoring() Option { return func(p *postgres) { p.monitored = true } }

// New returns the Postgres engine.
func New(options ...Option) engine.Engine {
	p := &postgres{}
	for _, option := range options {
		option(p)
	}
	if p.open == nil {
		p.open = p.connect
	}
	if p.login == nil {
		p.login = p.enter
	}
	return *p
}

func (postgres) Name() v1alpha1.EngineName { return v1alpha1.EnginePostgres }

func (postgres) AddToScheme(scheme *runtime.Scheme) error {
	return errors.Join(cnpgv1.AddToScheme(scheme), monitoringv1.AddToScheme(scheme))
}

func (postgres) Owns() []client.Object {
	return []client.Object{&cnpgv1.Cluster{}, &cnpgv1.Database{}, &cnpgv1.Pooler{}, &cnpgv1.ScheduledBackup{}}
}

func failed(reason, format string, args ...any) engine.Observed {
	return engine.Observed{Phase: v1alpha1.PhaseFailed, Reason: reason, Message: fmt.Sprintf(format, args...)}
}

// Validate checks a database against the catalog and the parameter policy.
func (p postgres) Validate(ctx context.Context, reader client.Reader, before, after *v1alpha1.Database) error {
	if reserved(after.Name) {
		return invalid.At("metadata.name", "%s", reservedMessage(after.Name))
	}
	if err := p.checkExposure(before, after); err != nil {
		return err
	}
	var catalog v1alpha1.PostgresCatalog
	if err := reader.Get(ctx, client.ObjectKey{Name: catalogName}, &catalog); client.IgnoreNotFound(err) != nil {
		return err
	}
	major := after.Spec.Postgres.Version
	if before != nil && before.Spec.Postgres.Version != major {
		return checkMajor(&catalog, before, after)
	}
	had := func(string) bool { return false }
	if before != nil {
		had = func(name string) bool { return slices.Contains(extensions(before), name) }
	}
	if err := checkRelease(ctx, reader, &catalog, before, after); err != nil {
		return err
	}
	published, message := find(&catalog, major)
	if message != "" && before == nil {
		return invalid.At("spec.postgres.version", "%s", message)
	}
	for _, name := range extensions(after) {
		if _, message := offered(published, name); message != "" && !had(name) {
			return invalid.At("spec.postgres.extensions", "%s", message)
		}
	}
	for _, name := range extensions(after) {
		for _, needed := range definition(published, name).Requires {
			if !slices.Contains(extensions(after), needed) {
				return invalid.At("spec.postgres.extensions", "the extension %q needs %q; enable or disable both", name, needed)
			}
		}
	}
	if err := canGrow(ctx, reader, before, after); err != nil {
		return err
	}
	var policy v1alpha1.ParameterPolicy
	if err := reader.Get(ctx, client.ObjectKey{Name: policyName}, &policy); client.IgnoreNotFound(err) != nil {
		return err
	}
	return checkParameters(&policy, before, after)
}

func reserved(name string) bool {
	return name == "postgres" || name == manager || name == "template0" || name == "template1"
}

func reservedMessage(name string) string {
	return fmt.Sprintf("The name %q has a use of its own in every database; create the database under another name", name)
}

// find returns the published version of a major, or a message that says which there are.
func find(catalog *v1alpha1.PostgresCatalog, major string) (v1alpha1.PostgresVersion, string) {
	var majors []string
	for _, v := range catalog.Spec.Versions {
		if v.Major == major {
			return v, ""
		}
		majors = append(majors, v.Major)
	}
	return v1alpha1.PostgresVersion{Major: major}, fmt.Sprintf("Postgres %s is not published; the published versions are: %s", major, strings.Join(majors, ", "))
}

// offered returns an extension on offer, or a message that says which there are.
func offered(published v1alpha1.PostgresVersion, name string) (v1alpha1.CatalogExtension, string) {
	var names []string
	for _, e := range published.Extensions {
		if e.Name == name {
			return e, ""
		}
		names = append(names, e.Name)
	}
	slices.Sort(names)
	return v1alpha1.CatalogExtension{}, fmt.Sprintf("the extension %q is not on offer for Postgres %s; on offer are: %s", name, published.Major, strings.Join(names, ", "))
}

func (p postgres) Reconcile(ctx context.Context, c client.Client, db *v1alpha1.Database, preset v1alpha1.ComputePresetSpec, store engine.Store, renew bool) (engine.Observed, error) {
	var running cnpgv1.Cluster
	if err := c.Get(ctx, client.ObjectKeyFromObject(db), &running); client.IgnoreNotFound(err) != nil {
		return engine.Observed{}, err
	}
	do := func(db *v1alpha1.Database, base *cnpgv1.Cluster, j *journey) (engine.Observed, error) {
		return p.run(ctx, c, db, preset, store, renew, base, j)
	}
	if running.UID == "" {
		return do(db, nil, nil)
	}
	return p.travel(ctx, c, db, &running, do)
}

// run makes a database what it has to be at one version. With base, it starts from that and not
// from what runs. The journey is noted on the cluster.
func (p postgres) run(ctx context.Context, c client.Client, db *v1alpha1.Database, preset v1alpha1.ComputePresetSpec, store engine.Store, renew bool, base *cnpgv1.Cluster, j *journey) (engine.Observed, error) {
	var catalog v1alpha1.PostgresCatalog
	if err := c.Get(ctx, client.ObjectKey{Name: catalogName}, &catalog); client.IgnoreNotFound(err) != nil {
		return engine.Observed{}, err
	}
	var running *cnpgv1.Cluster
	existing := &cnpgv1.Cluster{}
	switch err := c.Get(ctx, client.ObjectKeyFromObject(db), existing); {
	case err == nil:
		running = existing
	case !apierrors.IsNotFound(err):
		return engine.Observed{}, err
	}

	logical := &cnpgv1.Database{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(db), logical); client.IgnoreNotFound(err) != nil {
		return engine.Observed{}, err
	}
	leaving := leaving(db, logical)
	cluster, problem := describe(db, preset, &catalog, cmp.Or(base, running), leaving)
	if problem != nil {
		if running != nil {
			problem.Version, problem.Instances, problem.ReadyInstances = running.Annotations[versionAnnotation], count(running.Spec.Instances), count(running.Status.ReadyInstances)
		}
		return *problem, nil
	}
	if p.external.Domain != "" {
		// In every database, so that opening one does not change its certificate.
		names := &cluster.Spec.Certificates.ServerAltDNSNames
		*names = append(*names, p.external.host(db))
	}
	if j != nil {
		cluster.Annotations[journeyAnnotation] = j.text()
	}
	connections := pooler(db, preset)
	hold(cluster, running, connections, renew, time.Now())
	waiting := imageFirst(cluster, running)
	if running == nil {
		if err := p.closed(ctx, c, db); err != nil {
			return engine.Observed{}, err
		}
	}
	if err := own(ctx, c, db, db.Name, archive(db, store)); err != nil {
		return engine.Observed{}, err
	}
	if p.monitored {
		if err := own(ctx, c, db, db.Name, monitor(db)); err != nil {
			return engine.Observed{}, err
		}
	}
	if running != nil && db.Spec.State == v1alpha1.StateStopped && running.Annotations[hibernationAnnotation] != "on" {
		// One that does not answer is stopped all the same.
		if at, err := p.Mark(ctx, c, db, false); err == nil {
			cluster.Annotations[markedAnnotation] = at.UTC().Format(time.RFC3339)
		}
	}
	if err := own(ctx, c, db, db.Name, cluster); err != nil {
		return engine.Observed{}, err
	}
	if running != nil {
		if err := abandon(ctx, c, db, running, cluster.Spec.Instances); err != nil {
			return engine.Observed{}, err
		}
	}
	before, attached := logical, extensionsOf(cluster)
	logical = &cnpgv1.Database{ObjectMeta: metav1.ObjectMeta{Name: db.Name, Namespace: db.Namespace}, Spec: cnpgv1.DatabaseSpec{
		ClusterRef: corev1.LocalObjectReference{Name: db.Name}, Name: inside(db), Owner: inside(db),
		// Deleting this object must never drop data.
		ReclaimPolicy: cnpgv1.DatabaseReclaimRetain,
	}}
	// What needs another is dropped before it, and created after it.
	for _, name := range toDrop(db, before, attached) {
		logical.Spec.Extensions = append(logical.Spec.Extensions, cnpgv1.ExtensionSpec{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: name, Ensure: cnpgv1.EnsureAbsent}})
	}
	for _, name := range inOrder(extensions(db), attached) {
		logical.Spec.Extensions = append(logical.Spec.Extensions, cnpgv1.ExtensionSpec{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: name, Ensure: cnpgv1.EnsurePresent}})
	}
	if err := own(ctx, c, db, db.Name, logical); err != nil {
		return engine.Observed{}, err
	}
	if err := p.manage(ctx, c, db); err != nil {
		return engine.Observed{}, err
	}
	if err := own(ctx, c, db, db.Name, daily(db)); err != nil {
		return engine.Observed{}, err
	}
	if err := own(ctx, c, db, db.Name, connections); err != nil {
		return engine.Observed{}, err
	}
	outside, exposeErr := p.expose(ctx, c, db)
	if exposeErr != nil && !meta.IsNoMatchError(exposeErr) {
		return engine.Observed{}, exposeErr
	}
	o, err := observe(ctx, c, db, cluster, running)
	o.Endpoints = endpoints(db)
	o.Endpoints.External = outside
	if err == nil && o.Phase == v1alpha1.PhaseReady && exposeErr != nil {
		o.Phase, o.Reason = v1alpha1.PhaseFailed, "NoTraefik"
		o.Message = "The database runs and cannot be reached from outside the cluster, because Traefik's resource definitions (traefik.io) are not installed."
	}
	o.Upgrade = available(&catalog, db, cluster)
	if err == nil && running != nil && db.Spec.State != v1alpha1.StateStopped {
		o.Backups, err = backupsOf(ctx, c, db, running, time.Now())
	}
	if err == nil && o.Phase == v1alpha1.PhaseReady && waiting {
		o.Phase, o.Reason, o.Message = v1alpha1.PhasePending, "Upgrading", "The settings of the new version follow."
	}
	if err == nil && o.Phase == v1alpha1.PhaseStopped {
		o.Recovery, err = recovery(ctx, c, db, running, store)
	}
	if err == nil && o.Phase == v1alpha1.PhaseReady && db.Spec.Origin != nil && !cleaned(running) {
		o.Phase, o.Reason, o.Message = v1alpha1.PhasePending, "RemovingCredentials", "The credentials of the source are being removed."
		if err := p.clean(ctx, c, db, running); err != nil {
			o.Message += " It is tried again: " + err.Error() + "."
		}
		return o, nil
	}
	if err == nil && o.Phase == v1alpha1.PhaseReady {
		if err := first(ctx, c, db, cluster); err != nil {
			return o, err
		}
		o.Recovery, err = recovery(ctx, c, db, running, store)
	}
	return o, err
}

// Delete removes the cluster, and its pods and storage with it. The rest belongs to the Database
// and goes when that does.
func (postgres) Delete(ctx context.Context, c client.Client, db *v1alpha1.Database) (bool, error) {
	var cluster cnpgv1.Cluster
	if err := c.Get(ctx, client.ObjectKeyFromObject(db), &cluster); err != nil {
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(&cluster, db) {
		return true, nil
	}
	if cluster.DeletionTimestamp.IsZero() {
		return false, client.IgnoreNotFound(c.Delete(ctx, &cluster, client.Preconditions{UID: &cluster.UID}))
	}
	return false, nil
}

// extensions that are enabled: the flavor's, and those asked for.
func extensions(db *v1alpha1.Database) []string {
	enabled := slices.Clone(db.Spec.Postgres.Extensions)
	if db.Spec.Flavor == flavorVector && !slices.Contains(enabled, extensionVector) {
		enabled = append(enabled, extensionVector)
	}
	slices.Sort(enabled)
	return enabled
}

// describe says what the cluster of a database has to be, or what is wrong with the request.
// leaving are extensions that are no longer wanted and not dropped yet.
func describe(db *v1alpha1.Database, preset v1alpha1.ComputePresetSpec, catalog *v1alpha1.PostgresCatalog, running *cnpgv1.Cluster, leaving []string) (*cnpgv1.Cluster, *engine.Observed) {
	refuse := func(reason, format string, args ...any) (*cnpgv1.Cluster, *engine.Observed) {
		o := failed(reason, format, args...)
		return nil, &o
	}
	if reserved(db.Name) {
		return refuse("ReservedName", "%s", reservedMessage(db.Name))
	}
	major := db.Spec.Postgres.Version
	published, message := find(catalog, major)
	if message != "" && running == nil {
		return refuse("VersionNotPublished", "%s", message)
	}
	image, version, upgrades := published.Image, published.Version, false
	if running != nil {
		// A published minor version arrives when the database is told to take it, and a major one by
		// an upgrade, which starts from another base.
		if upgrades = message == "" && told(db, published, running); !upgrades {
			image, version = running.Spec.ImageName, running.Annotations[versionAnnotation]
		}
		if now, _, _ := strings.Cut(version, "."); now != major {
			return refuse("MajorVersionChanged", "This database runs Postgres %s, and not %s.", now, major)
		}
	}

	parameters := map[string]string{
		"shared_buffers":       kilobytes(preset.Postgres.SharedBuffers),
		"effective_cache_size": kilobytes(preset.Postgres.EffectiveCacheSize),
		"work_mem":             kilobytes(preset.Postgres.WorkMem),
		"maintenance_work_mem": kilobytes(preset.Postgres.MaintenanceWorkMem),
		"max_connections":      strconv.Itoa(int(preset.Postgres.MaxConnections)),
		// Any of its settings has the operator load and create pg_stat_statements.
		"pg_stat_statements.track": "top",
		// It keeps statements such as ALTER ROLE … PASSWORD as they are, with what they say.
		"pg_stat_statements.track_utility": "off",
	}
	if db.Spec.Flavor == flavorVector {
		more := preset.Postgres.MaintenanceWorkMem.DeepCopy()
		more.Mul(vectorWorkMemory)
		parameters["maintenance_work_mem"] = kilobytes(more)
	}

	var images []cnpgv1.ExtensionConfiguration
	var preload []string
	inUse, existing := map[string]v1alpha1.CatalogExtension{}, extensionsOf(running)
	if upgrades {
		existing = renewed(published, running)
	}
	for _, name := range slices.Sorted(slices.Values(append(extensions(db), leaving...))) {
		// As with the server's image, what runs changes in the maintenance window, and stays when
		// the administrator takes it off the list.
		extension, enabled := existing[name]
		if !enabled {
			var message string
			if extension, message = offered(published, name); message != "" {
				return refuse("ExtensionNotOffered", "%s", message)
			}
		}
		inUse[name] = extension
		if extension.PreloadLibrary != "" {
			preload = append(preload, extension.PreloadLibrary)
		}
		maps.Copy(parameters, extension.Settings)
		if extension.Image == "" {
			continue
		}
		attached := cnpgv1.ExtensionConfiguration{Name: name, ImageVolumeSource: corev1.ImageVolumeSource{Reference: extension.Image}, LdLibraryPath: extension.LibraryPaths}
		for _, variable := range slices.Sorted(maps.Keys(extension.Environment)) {
			attached.Env = append(attached.Env, cnpgv1.ExtensionEnvVar{Name: variable, Value: extension.Environment[variable]})
		}
		images = append(images, attached)
	}
	for name, value := range db.Spec.Postgres.Parameters {
		if locked[name] == "" {
			parameters[name] = value
		}
	}
	definitions, _ := json.Marshal(inUse) // Strings only, so it cannot fail.

	instances := 1 + int(db.Spec.ReadReplicas)
	if db.Spec.Shape == highlyAvailable {
		instances++
	}
	// With one instance a disruption budget would only keep a node from being drained.
	budget := instances > 1
	hibernation := "off"
	if db.Spec.State == v1alpha1.StateStopped {
		hibernation = "on"
	}
	resources := corev1.ResourceList{corev1.ResourceCPU: preset.CPU, corev1.ResourceMemory: preset.Memory}
	annotations := map[string]string{versionAnnotation: version, extensionsAnnotation: string(definitions), hibernationAnnotation: hibernation,
		podsAnnotation: podsAsked(image, string(definitions), preset)}
	if cleaned(running) {
		annotations[cleanedAnnotation] = "true"
	}
	if running != nil && hibernation == "on" && marked(running) != nil {
		annotations[markedAnnotation] = running.Annotations[markedAnnotation]
	}
	start, sources := bootstrap(db)
	return &cnpgv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: db.Name, Namespace: db.Namespace, Annotations: annotations},
		Spec: cnpgv1.ClusterSpec{
			Instances:         instances,
			ImageName:         image,
			PriorityClassName: priorityClass,
			EnablePDB:         &budget,
			// Each instance on a node of its own, in every shape: the operator restarts all of them
			// when this changes, and a change of shape must not stop the primary.
			Affinity: cnpgv1.AffinityConfiguration{PodAntiAffinityType: "required", TopologyKey: corev1.LabelHostname},
			StorageConfiguration: cnpgv1.StorageConfiguration{
				Size: db.Spec.Storage.String(),
			},
			Resources:               corev1.ResourceRequirements{Requests: resources, Limits: resources},
			ResourcesUpdateStrategy: cnpgv1.ResourcesUpdateStrategyInPlace,
			PrimaryUpdateMethod:     cnpgv1.PrimaryUpdateMethodSwitchover,
			MaxStopDelay:            stopSeconds,
			PrimaryLease:            &cnpgv1.PrimaryLeaseConfiguration{RetryPeriodSeconds: new(int32(leaseRetrySeconds))},
			Bootstrap:               start,
			ExternalClusters:        sources,
			// The operator's certificate names its own services. The pooler presents the same one.
			Certificates: &cnpgv1.CertificatesConfiguration{ServerAltDNSNames: hostNames(poolerName(db), db.Namespace)},
			Plugins:      backupPlugins(db),
			PostgresConfiguration: cnpgv1.PostgresConfiguration{
				Parameters: parameters,
				// The operator ends pg_hba with a rule that accepts connections without TLS too.
				PgHBA:               access(db, running),
				Extensions:          images,
				AdditionalLibraries: preload,
			},
		},
	}, nil
}

// stopSeconds is how long an instance may take to stop. The operator's own default is half an hour,
// and an old primary with a backup plugin takes all of it: it hangs after Postgres has stopped, and
// there is no standby until Kubernetes ends it (cloudnative-pg issue 11982, in 1.31.0). It leaves a
// large database time to write everything out, so that it stops cleanly.
const stopSeconds = 300

// leaseRetrySeconds is how often a standby asks for the lease that makes it the primary, and the
// primary renews it. The operator's own default is two seconds, and a planned change waits that long
// when the standby asks just before the old primary lets go. It does not shorten the wait that guards
// against two primaries: that is the lease's duration, which stays as the operator sets it.
const leaseRetrySeconds = 1

// count narrows a number of instances, of which there are never more than a few.
func count(n int) int32 { return int32(min(n, math.MaxInt32)) } //nolint:gosec // Bounded here.

// kilobytes writes an amount in the unit Postgres takes for every memory setting.
func kilobytes(q resource.Quantity) string { return strconv.FormatInt(q.Value()/1024, 10) + "kB" }

// own writes an object that belongs to a resource of Isotope and is about a database.
func own(ctx context.Context, c client.Client, owner client.Object, database string, object client.Object) error {
	return apply.Object(ctx, c, owner, object, labels(database))
}

func labels(database string) map[string]string {
	return map[string]string{"isotope.splittingatom.io/database": database}
}

// observe says how far the operator has got.
func observe(ctx context.Context, c client.Client, db *v1alpha1.Database, wanted, running *cnpgv1.Cluster) (engine.Observed, error) {
	o := engine.Observed{Phase: v1alpha1.PhasePending, Version: wanted.Annotations[versionAnnotation], Instances: count(wanted.Spec.Instances),
		Reason: "Creating", Message: "The database is being created."}
	if running == nil {
		return o, nil
	}
	o.ReadyInstances = count(running.Status.ReadyInstances)
	if db.Spec.State == v1alpha1.StateStopped {
		if meta.IsStatusConditionTrue(running.Status.Conditions, hibernationAnnotation) {
			o.Phase, o.Reason, o.Message = v1alpha1.PhaseStopped, "Stopped", "The database is stopped. Its data and endpoints are kept."
			return o, nil
		}
		o.Reason, o.Message = "Stopping", "The database is stopping."
		return o, nil
	}
	if condition := meta.FindStatusCondition(running.Status.Conditions, hibernationAnnotation); condition != nil && o.ReadyInstances == 0 {
		o.Reason, o.Message = "Starting", "The database is starting."
		return o, nil
	}
	if phase := running.Status.Phase; phase == cnpgv1.PhaseHealthy || phase == phaseDiskFull {
		if growing, err := growing(ctx, c, db); err != nil {
			return o, err
		} else if growing != "" {
			o.Reason, o.Message = "GrowingStorage", growing
			return o, nil
		}
	}
	if o.ReadyInstances < o.Instances {
		if why, err := homeless(ctx, c, db); err != nil {
			return o, err
		} else if why != "" {
			// Failed, so that it can be changed back at once.
			o.Phase, o.Reason, o.Message = v1alpha1.PhaseFailed, "NoNode", why
			return o, nil
		}
	}
	if db.Spec.Origin != nil && o.ReadyInstances == 0 {
		if failed, err := unrestorable(ctx, c, db); err != nil {
			return o, err
		} else if failed {
			o.Phase, o.Reason, o.Message = v1alpha1.PhaseFailed, "RestoreFailed", "The database could not be restored. Its last change may be earlier than the time that was asked for; delete this one and restore to an earlier time, or to the latest state."
			return o, nil
		}
		o.Reason, o.Message = "Restoring", "The database is being restored from its backups."
		return o, nil
	}
	switch running.Status.Phase {
	case cnpgv1.PhaseHealthy:
		if o.ReadyInstances < o.Instances {
			o.Reason, o.Message = "Starting", fmt.Sprintf("%d of %d instances are ready.", o.ReadyInstances, o.Instances)
			return o, nil
		}
		if len(running.Status.ResizingPVC) > 0 {
			o.Reason, o.Message = "GrowingStorage", "The storage is growing."
			return o, nil
		}
	case phaseDiskFull:
		o.StorageFull = true
		o.Phase, o.Reason, o.Message = v1alpha1.PhaseFailed, "StorageFull", "The storage is full, and the database does not run. Give it more storage."
		return o, nil
	case "", cnpgv1.PhaseFirstPrimary:
		return o, nil
	case cnpgv1.PhaseCreatingReplica:
		o.Reason, o.Message = "AddingReplica", fmt.Sprintf("A replica is being added; %d of %d instances are ready.", o.ReadyInstances, o.Instances)
		return o, nil
	case cnpgv1.PhaseFailOver, cnpgv1.PhaseSwitchover:
		o.Reason, o.Message = "Switchover", "Another instance is taking over as primary."
		return o, nil
	case cnpgv1.PhaseUnrecoverable, cnpgv1.PhaseDefinitionInvalid, cnpgv1.PhaseCannotCreateClusterObjects,
		cnpgv1.PhaseUnknownPlugin, cnpgv1.PhaseFailurePlugin, cnpgv1.PhaseImageCatalogError, cnpgv1.PhaseArchitectureBinaryMissing:
		o.Phase, o.Reason, o.Message = v1alpha1.PhaseFailed, "ClusterFailed", running.Status.Phase+": "+running.Status.PhaseReason
		return o, nil
	default:
		o.Reason, o.Message = "Changing", fmt.Sprintf("%s; %d of %d instances are ready.", running.Status.Phase, o.ReadyInstances, o.Instances)
		return o, nil
	}
	var logical cnpgv1.Database
	if err := c.Get(ctx, client.ObjectKeyFromObject(db), &logical); client.IgnoreNotFound(err) != nil {
		return o, err
	}
	// The operator notes the generation only when it succeeded with it.
	if applied := logical.Status.Applied; applied != nil && !*applied {
		return notApplied(o, &logical), nil
	} else if applied == nil || logical.Status.ObservedGeneration != logical.Generation {
		o.Reason, o.Message = "ApplyingExtensions", applyingExtensions
		return o, nil
	}
	var deployment appsv1.Deployment
	if err := c.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: poolerName(db)}, &deployment); client.IgnoreNotFound(err) != nil {
		return o, err
	}
	if deployment.Status.ReadyReplicas < poolers(db) {
		o.Reason, o.Message = "StartingPooler", "The pooled endpoint is starting."
		return o, nil
	}
	o.Phase, o.Reason, o.Message = v1alpha1.PhaseReady, "Ready", "The database is running."
	return o, nil
}
