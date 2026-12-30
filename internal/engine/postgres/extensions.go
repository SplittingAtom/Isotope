package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

// extensionsAnnotation holds the catalog's entries of the extensions a cluster has, as they were
// when it got them.
const extensionsAnnotation = "isotope.splittingatom.io/extensions"

func extensionsOf(cluster *cnpgv1.Cluster) map[string]v1alpha1.CatalogExtension {
	entries := map[string]v1alpha1.CatalogExtension{}
	if cluster != nil {
		_ = json.Unmarshal([]byte(cluster.Annotations[extensionsAnnotation]), &entries) // Isotope wrote it.
	}
	return entries
}

// definition is the catalog's entry of an extension, or an empty one.
func definition(published v1alpha1.PostgresVersion, name string) v1alpha1.CatalogExtension {
	e, _ := offered(published, name)
	return e
}

// leaving returns the extensions that are no longer wanted and not dropped in the database yet.
// They need their image: without it what uses them cannot be read.
func leaving(db *v1alpha1.Database, logical *cnpgv1.Database) (names []string) {
	current := logical.Status.ObservedGeneration == logical.Generation
	for _, e := range logical.Spec.Extensions {
		dropped := current && e.Ensure == cnpgv1.EnsureAbsent &&
			slices.ContainsFunc(logical.Status.Extensions, func(s cnpgv1.DatabaseObjectStatus) bool { return s.Name == e.Name && s.Applied })
		if !dropped && !slices.Contains(extensions(db), e.Name) {
			names = append(names, e.Name)
		}
	}
	return names
}

// toDrop lists what the operator drops, or has dropped before. The order must not depend on
// how far it has got, because another order is another change, which it starts on again.
func toDrop(db *v1alpha1.Database, logical *cnpgv1.Database, definitions map[string]v1alpha1.CatalogExtension) (names []string) {
	var fresh []string
	for _, e := range logical.Spec.Extensions {
		switch {
		case slices.Contains(extensions(db), e.Name):
		case e.Ensure == cnpgv1.EnsureAbsent:
			names = append(names, e.Name)
		default:
			fresh = append(fresh, e.Name)
		}
	}
	fresh = inOrder(fresh, definitions)
	slices.Reverse(fresh)
	return append(names, fresh...)
}

// inOrder sorts extensions so that each comes after what it needs.
func inOrder(names []string, definitions map[string]v1alpha1.CatalogExtension) []string {
	var sorted []string
	var add func(name string, depth int)
	add = func(name string, depth int) {
		if slices.Contains(sorted, name) || !slices.Contains(names, name) || depth > len(names) {
			return
		}
		for _, needed := range definitions[name].Requires {
			add(needed, depth+1)
		}
		if !slices.Contains(sorted, name) {
			sorted = append(sorted, name)
		}
	}
	for _, name := range slices.Sorted(slices.Values(names)) {
		add(name, 0)
	}
	return sorted
}

const applyingExtensions = "The database's extensions are being enabled or disabled."

var (
	// inUse are Postgres' words for an extension that cannot be dropped.
	inUse = regexp.MustCompile(`depend on it|2BP01`)
	// notYet are its words for one that a restart is about to bring, and the operator's for a
	// server that is not there at the moment.
	notYet = regexp.MustCompile(`is not available|preload|cannot drop|closed|connect|shutting down|starting up`)
)

// notApplied says why the operator could not make the extensions what they should be. What it
// says may still be about an earlier list.
func notApplied(o engine.Observed, logical *cnpgv1.Database) engine.Observed {
	for _, s := range logical.Status.Extensions {
		if s.Applied {
			continue
		}
		at := slices.IndexFunc(logical.Spec.Extensions, func(e cnpgv1.ExtensionSpec) bool { return e.Name == s.Name })
		switch {
		case at < 0:
			continue
		case logical.Spec.Extensions[at].Ensure == cnpgv1.EnsureAbsent && inUse.MatchString(s.Message):
			o.Phase, o.Lasting, o.Reason = v1alpha1.PhaseFailed, true, "ExtensionInUse"
			o.Message = fmt.Sprintf("The database is running, but the extension %q could not be disabled, because something in the database uses it. Drop what uses it, or enable the extension again. Postgres says: %s", s.Name, s.Message)
			return o
		case logical.Spec.Extensions[at].Ensure == cnpgv1.EnsurePresent && !notYet.MatchString(s.Message):
			o.Phase, o.Reason, o.Message = v1alpha1.PhaseFailed, "ExtensionFailed", fmt.Sprintf("The extension %q could not be enabled. Postgres says: %s", s.Name, s.Message)
			return o
		}
	}
	o.Reason, o.Message = "ApplyingExtensions", applyingExtensions
	return o
}

// Restarts follows from how Kubernetes and Postgres take a change: an image or a library is
// there only from a start on, and so are most of the settings that follow the memory.
func (postgres) Restarts(ctx context.Context, reader client.Reader, before, after *v1alpha1.Database) ([]string, error) {
	if before.Spec.State == v1alpha1.StateStopped || after.Spec.State == v1alpha1.StateStopped {
		return nil, nil
	}
	var reasons []string
	var catalog v1alpha1.PostgresCatalog
	if err := reader.Get(ctx, client.ObjectKey{Name: catalogName}, &catalog); client.IgnoreNotFound(err) != nil {
		return nil, err
	}
	published, _ := find(&catalog, after.Spec.Postgres.Version)
	had, has := extensions(before), extensions(after)
	for _, name := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(had, has)))) {
		if slices.Contains(had, name) == slices.Contains(has, name) {
			continue
		}
		// One that is no longer on offer may have had an image.
		if e, missing := offered(published, name); missing != "" || e.Image != "" || e.PreloadLibrary != "" {
			reasons = append(reasons, fmt.Sprintf("the extension %q is added to the server or taken from it", name))
		}
	}
	var policy v1alpha1.ParameterPolicy
	if err := reader.Get(ctx, client.ObjectKey{Name: policyName}, &policy); client.IgnoreNotFound(err) != nil {
		return nil, err
	}
	for _, name := range restartingParameters(before, after, &policy) {
		reasons = append(reasons, fmt.Sprintf("the parameter %q is read only when Postgres starts", name))
	}
	if before.Spec.Preset != after.Spec.Preset {
		var from, to v1alpha1.ComputePreset
		if err := reader.Get(ctx, client.ObjectKey{Name: before.Spec.Preset}, &from); err != nil {
			return nil, err
		}
		if err := reader.Get(ctx, client.ObjectKey{Name: after.Spec.Preset}, &to); err != nil {
			return nil, err
		}
		if from.Spec.Memory.Cmp(to.Spec.Memory) != 0 || !equality.Semantic.DeepEqual(from.Spec.Postgres, to.Spec.Postgres) {
			reasons = append(reasons, "the memory settings change")
		}
	}
	return reasons, nil
}
