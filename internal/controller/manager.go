// Package controller turns Isotope resources into what they describe.
package controller

import (
	"cmp"
	"log/slog"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/admission"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/objectstore"
	"github.com/splittingatom/isotope/internal/settings"
)

// Options are the settings of an installation.
type Options struct {
	// Namespace the control plane runs in. Its replicas agree there on which one acts.
	Namespace string
	// Limits that apply until the administrator sets others. The four of the default quota are
	// needed; the rest, left out, are those of settings.Installed.
	Limits v1alpha1.PlatformSettingsSpec
	// Clock is for tests.
	Clock func() time.Time
	// DefaultProject is created in a new installation, or none when empty.
	DefaultProject string
	// Engines that run databases.
	Engines engine.Set
	// OpenStore connects to object stores; left out, it is objectstore.Open.
	OpenStore objectstore.Opener
	// Webhook serves the admission check, or nil to leave it out.
	Webhook webhook.Server
	// History keeps finished operations, or nil to leave them where they are.
	History History
	// LogOperations writes finished operations to the log too.
	LogOperations bool
	// Settle is how long a changed database has to look right; left out, 15 seconds.
	Settle time.Duration
	// Passes is how long a failure may take to pass by itself before it is shown; left out, 30
	// seconds.
	Passes time.Duration
	// MetricsAddress is where Prometheus finds what the controller knows, or empty for nowhere.
	MetricsAddress string
	// NamespaceLabels go on the namespace of every project, such as one that Prometheus looks for.
	NamespaceLabels map[string]string
	// API is who the API server is; left out, its service account.
	API *rbacv1.Subject
	Log *slog.Logger
}

// The leader election lock, and the events that go with it.
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,namespace=isotope-system,verbs=get;create;update
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,namespace=isotope-system,verbs=create;patch
// +kubebuilder:rbac:groups="",resources=events,namespace=isotope-system,verbs=create;patch

// New returns the manager that runs every controller, ready to start.
func New(cluster *rest.Config, options Options) (ctrl.Manager, error) {
	scheme := kruntime.NewScheme()
	adders := []func(*kruntime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme}
	for _, e := range options.Engines.All() {
		adders = append(adders, e.AddToScheme)
	}
	for _, add := range adders {
		if err := add(scheme); err != nil {
			return nil, err
		}
	}
	logger := logr.FromSlogHandler(options.Log.Handler())
	ctrl.SetLogger(logger) // For the parts of the library that have no manager to ask.
	unique := true         // A name is unique in a process, and a test starts several managers in one.
	manager, err := ctrl.NewManager(cluster, ctrl.Options{
		Scheme: scheme,
		Logger: logger,
		// Secrets are read one at a time, and never held in memory by the thousand.
		Client:     client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&corev1.Secret{}}}},
		Controller: config.Controller{SkipNameValidation: &unique},
		// Health is served by the process package.
		Metrics:       metricsserver.Options{BindAddress: cmp.Or(options.MetricsAddress, "0")},
		WebhookServer: options.Webhook,
		// Two replicas run, and one acts. It gives up its lock when it stops, so that the other
		// takes over at once.
		LeaderElection:                true,
		LeaderElectionID:              "isotope-controller",
		LeaderElectionNamespace:       options.Namespace,
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		return nil, err
	}
	if options.MetricsAddress != "" {
		if err := metrics.Registry.Register(gauges{manager.GetClient()}); err != nil {
			return nil, err
		}
	}
	if options.API == nil {
		options.API = &rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "isotope-api", Namespace: options.Namespace}
	}
	if options.OpenStore == nil {
		options.OpenStore = objectstore.Open
	}
	limits := settings.Source{Reader: manager.GetClient(), Defaults: settings.Fill(options.Limits, settings.Installed())}
	if err := (&settingsReconciler{Client: manager.GetClient(), defaults: limits.Defaults}).setup(manager); err != nil {
		return nil, err
	}
	stores := stores{reader: manager.GetClient(), live: manager.GetAPIReader(), namespace: options.Namespace, open: options.OpenStore}
	operations := operations{Client: manager.GetClient(), live: manager.GetAPIReader(), settle: cmp.Or(options.Settle, defaultSettle), passes: cmp.Or(options.Passes, defaultPasses), kept: options.History != nil}
	if options.History != nil {
		keeper := &keeper{Client: manager.GetClient(), history: options.History}
		if options.LogOperations {
			keeper.log = options.Log
		}
		if err := keeper.setup(manager); err != nil {
			return nil, err
		}
		if err := manager.Add(&meter{client: manager.GetClient(), history: options.History, stores: stores, log: options.Log}); err != nil {
			return nil, err
		}
		if err := manager.Add(&pruner{options.History, limits, options.Log}); err != nil {
			return nil, err
		}
	}
	if err := (&storeReconciler{Client: manager.GetClient(), stores: stores}).setup(manager); err != nil {
		return nil, err
	}
	if err := (&backupReconciler{Client: manager.GetClient(), stores: stores, engines: options.Engines, operations: operations}).setup(manager); err != nil {
		return nil, err
	}
	if err := (&credentialReconciler{Client: manager.GetClient(), engines: options.Engines, operations: operations}).setup(manager); err != nil {
		return nil, err
	}
	if err := (&networkReconciler{Client: manager.GetClient(), engines: options.Engines}).setup(manager); err != nil {
		return nil, err
	}
	if err := (&deletedReconciler{Client: manager.GetClient(), engines: options.Engines, stores: stores}).setup(manager); err != nil {
		return nil, err
	}
	if err := (&restoreReconciler{Client: manager.GetClient(), engines: options.Engines, stores: stores}).setup(manager); err != nil {
		return nil, err
	}
	if err := (&checkReconciler{Client: manager.GetClient(), live: manager.GetAPIReader(), engines: options.Engines, operations: operations}).setup(manager); err != nil {
		return nil, err
	}
	if err := (&projectReconciler{Client: manager.GetClient(), live: manager.GetAPIReader(), namespace: options.Namespace, labels: options.NamespaceLabels, settings: limits}).setup(manager); err != nil {
		return nil, err
	}
	if err := (&databaseReconciler{Client: manager.GetClient(), engines: options.Engines, stores: stores, operations: operations,
		settings: limits, clock: options.Clock, reader: *options.API}).setup(manager); err != nil {
		return nil, err
	}
	if err := manager.Add(&firstInstall{client: manager.GetClient(), live: manager.GetAPIReader(), project: options.DefaultProject, engines: options.Engines, log: options.Log}); err != nil {
		return nil, err
	}
	if options.Webhook != nil {
		if err := (&admission.Check{Reader: manager.GetAPIReader(), Engines: options.Engines,
			Settings: settings.Source{Reader: manager.GetAPIReader(), Defaults: limits.Defaults}}).Register(manager); err != nil {
			return nil, err
		}
	}
	return manager, nil
}
