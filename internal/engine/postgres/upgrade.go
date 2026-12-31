package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/invalid"
)

// release names what a running database would get of a published version: the server's image and
// those of the extensions it has. An image can be published again under the same version.
func release(published v1alpha1.PostgresVersion, running *cnpgv1.Cluster) string {
	content, _ := json.Marshal([]any{published.Image, renewed(published, running)}) // Strings only, so it cannot fail.
	return fmt.Sprintf("%s-%x", published.Version, sha256.Sum256(content))[:len(published.Version)+9]
}

// renewed is the extensions that a cluster has, as they are published now. One that was taken off
// the list stays as it is.
func renewed(published v1alpha1.PostgresVersion, running *cnpgv1.Cluster) map[string]v1alpha1.CatalogExtension {
	entries := extensionsOf(running)
	for name := range entries {
		if e, missing := offered(published, name); missing == "" {
			entries[name] = e
		}
	}
	return entries
}

// available is the minor upgrade that a running database could have, or nil.
func available(catalog *v1alpha1.PostgresCatalog, db *v1alpha1.Database, running *cnpgv1.Cluster) *engine.Upgrade {
	published, missing := find(catalog, db.Spec.Postgres.Version)
	if running == nil || missing != "" || minor(published.Version) < minor(running.Annotations[versionAnnotation]) {
		return nil
	}
	if published.Image == running.Spec.ImageName && equality.Semantic.DeepEqual(renewed(published, running), extensionsOf(running)) {
		return nil
	}
	return &engine.Upgrade{Version: published.Version, Release: release(published, running)}
}

func minor(version string) int {
	_, text, _ := strings.Cut(version, ".")
	n, _ := strconv.Atoi(text)
	return n
}

// told says whether a database has been told to run what is published now.
func told(db *v1alpha1.Database, published v1alpha1.PostgresVersion, running *cnpgv1.Cluster) bool {
	return db.Spec.Postgres.Release != "" && db.Spec.Postgres.Release == release(published, running)
}

// checkRelease refuses an upgrade to anything but what is available.
func checkRelease(ctx context.Context, reader client.Reader, catalog *v1alpha1.PostgresCatalog, before, after *v1alpha1.Database) error {
	wanted := after.Spec.Postgres.Release
	if before != nil && before.Spec.Postgres.Release == wanted || before == nil && wanted == "" {
		return nil
	}
	if before == nil {
		return invalid.At("spec.postgres.release", "a new database runs what is published, so leave the release out")
	}
	if after.Spec.State == v1alpha1.StateStopped {
		return invalid.At("spec.postgres.release", "the database %q is stopped; it can be upgraded when it runs", after.Name)
	}
	var running cnpgv1.Cluster
	if err := reader.Get(ctx, client.ObjectKeyFromObject(after), &running); client.IgnoreNotFound(err) != nil {
		return err
	} else if apierrors.IsNotFound(err) {
		return invalid.At("spec.postgres.release", "the database %q does not run yet", after.Name)
	}
	upgrade := available(catalog, after, &running)
	if upgrade == nil {
		return invalid.At("spec.postgres.release", "there is no upgrade for the database %q; it runs Postgres %s", after.Name, running.Annotations[versionAnnotation])
	}
	if wanted != upgrade.Release {
		return invalid.At("spec.postgres.release", "the upgrade for the database %q is %q, and %q was requested", after.Name, upgrade.Release, wanted)
	}
	return nil
}

// imageFirst keeps the parameters as they are while the server's image changes. The operator
// refuses both in one step; the parameters follow in the next.
func imageFirst(cluster, running *cnpgv1.Cluster) (waiting bool) {
	if running == nil || cluster.Spec.ImageName == running.Spec.ImageName {
		return false
	}
	wanted, now := cluster.Spec.PostgresConfiguration.Parameters, running.Spec.PostgresConfiguration.Parameters
	for _, name := range slices.Sorted(maps.Keys(wanted)) {
		if wanted[name] != now[name] {
			waiting = true
		}
	}
	cluster.Spec.PostgresConfiguration.Parameters = maps.Clone(now)
	return waiting
}
