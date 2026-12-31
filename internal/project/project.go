// Package project holds what the controller and the admission check both need to know about a
// project: its namespace, and what stands in the way of deleting it.
package project

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// maxNamed is how many things of one kind a refusal names.
const maxNamed = 5

// StoreSecret is the copy, in a project's namespace, of the keys of its object store. The tools
// that make the backups read it there.
const StoreSecret = "isotope-object-store" //nolint:gosec // A name, and no secret.

// Namespace is the name of the namespace a project owns. The prefix keeps a project from
// claiming a namespace such as kube-system.
func Namespace(project string) string { return "iso-" + project }

// Of is the name of the project that a namespace is made for.
func Of(namespace string) string { return strings.TrimPrefix(namespace, Namespace("")) }

// Owns says whether the namespace is this project's, and not one that was there before or an
// earlier project's of the same name.
func Owns(p *v1alpha1.Project, namespace *corev1.Namespace) bool {
	return metav1.IsControlledBy(namespace, p)
}

// Remaining says what a project still has that must go before it can, such as
// "2 databases (notes, shop)", or nothing. Give it a reader without a cache: a database made a
// moment ago has to count.
func Remaining(ctx context.Context, reader client.Reader, p *v1alpha1.Project) (string, error) {
	var namespace corev1.Namespace
	err := reader.Get(ctx, client.ObjectKey{Name: Namespace(p.Name)}, &namespace)
	if apierrors.IsNotFound(err) || err == nil && !Owns(p, &namespace) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var databases v1alpha1.DatabaseList
	if err := reader.List(ctx, &databases, client.InNamespace(namespace.Name)); err != nil {
		return "", err
	}
	var backups v1alpha1.BackupList
	if err := reader.List(ctx, &backups, client.InNamespace(namespace.Name)); err != nil {
		return "", err
	}
	var deleted v1alpha1.DeletedDatabaseList
	if err := reader.List(ctx, &deleted, client.InNamespace(namespace.Name)); err != nil {
		return "", err
	}
	var parts []string
	add := func(kind string, names []string) {
		if len(names) == 0 {
			return
		}
		if len(names) != 1 {
			kind += "s"
		}
		shown := strings.Join(names[:min(len(names), maxNamed)], ", ")
		if len(names) > maxNamed {
			shown += ", …"
		}
		parts = append(parts, fmt.Sprintf("%d %s (%s)", len(names), kind, shown))
	}
	add("database", names(databases.Items, func(d v1alpha1.Database) string { return d.Name }))
	add("deleted but still restorable database", names(deleted.Items, func(d v1alpha1.DeletedDatabase) string { return d.Name }))
	add("retained backup", names(backups.Items, func(b v1alpha1.Backup) string { return b.Name }))
	return strings.Join(parts, " and "), nil
}

func names[T any](items []T, name func(T) string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = name(item)
	}
	return out
}
