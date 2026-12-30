// Package postgres runs Postgres databases with CloudNativePG. It is the only package that
// knows either. The rest of Isotope uses it as an engine.Engine.
package postgres

import (
	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

type postgres struct{}

// New returns the Postgres engine.
func New() engine.Engine { return postgres{} }

func (postgres) Name() v1alpha1.EngineName { return v1alpha1.EnginePostgres }

func (postgres) AddToScheme(scheme *runtime.Scheme) error { return cnpgv1.AddToScheme(scheme) }

func (postgres) Owns() []client.Object {
	return []client.Object{&cnpgv1.Cluster{}, &cnpgv1.Pooler{}, &cnpgv1.ScheduledBackup{}}
}
