// Package engine is the seam between Isotope and the software that runs a database.
// Everything that knows about Postgres or CloudNativePG is behind Engine, in a package
// only the binaries import. There is no plugin system: an engine is compiled in.
package engine

import (
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// Engine runs databases of one kind. The controller tickets add to it.
type Engine interface {
	// Name is the value of a Database's engine field.
	Name() v1alpha1.EngineName
	// AddToScheme registers the resources the engine creates.
	AddToScheme(*runtime.Scheme) error
	// Owns lists the kinds the engine creates for a database, for the controller to watch.
	Owns() []client.Object
}

// Set is the engines of a binary.
type Set struct{ engines []Engine }

// NewSet returns the set of the given engines.
func NewSet(engines ...Engine) Set { return Set{engines} }

// All returns every engine.
func (s Set) All() []Engine { return slices.Clone(s.engines) }

// For returns the engine that runs a database.
func (s Set) For(database *v1alpha1.Database) (Engine, error) {
	names := make([]string, 0, len(s.engines))
	for _, e := range s.engines {
		if e.Name() == database.Spec.Engine {
			return e, nil
		}
		names = append(names, string(e.Name()))
	}
	return nil, fmt.Errorf("no engine %q; the engines are: %s", database.Spec.Engine, strings.Join(names, ", "))
}
