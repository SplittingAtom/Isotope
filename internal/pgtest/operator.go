package pgtest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// Operator stands in for CloudNativePG where only Kubernetes' API runs: it makes a real server
// for each database, with the statements its Cluster has for that and the password in the
// Secret. Its Open logs in as Isotope's role.
type Operator struct {
	t       *testing.T
	mu      sync.Mutex
	servers map[string]string
	first   map[string][]string // The statements that each was made with, by the name it has inside.
}

// StartOperator returns one that lasts as long as the test.
func StartOperator(t *testing.T) *Operator {
	t.Helper()
	return &Operator{t: t, servers: map[string]string{}, first: map[string][]string{}}
}

// As logs in to a database that Open has made.
func (o *Operator) As(ctx context.Context, database, user, password string) (*pgx.Conn, error) {
	o.mu.Lock()
	server, ok := o.servers[database]
	o.mu.Unlock()
	if !ok {
		return nil, errors.New("there is no database " + database)
	}
	return login(ctx, server, database, user, password)
}

func login(ctx context.Context, server, database, user, password string) (*pgx.Conn, error) {
	config, err := pgx.ParseConfig(server)
	if err != nil {
		return nil, err
	}
	config.Database = database
	if user != "" {
		config.User, config.Password = user, password
	}
	if user == "isotope" {
		config.RuntimeParams["role"] = "isotope_admin" // As Isotope itself does.
	}
	return pgx.ConnectConfig(ctx, config)
}

// Login is As, for a database that Open has made and with settings of the caller.
func (o *Operator) Login(ctx context.Context, _ client.Client, db *v1alpha1.Database, user, password string, configure func(*pgx.ConnConfig)) (*pgx.Conn, error) {
	o.mu.Lock()
	server := o.servers[db.Name]
	o.mu.Unlock()
	config, err := pgx.ParseConfig(server)
	if err != nil {
		return nil, err
	}
	config.Database, config.User, config.Password = v1alpha1.Inside(db.Name, &db.Spec), user, password
	configure(config)
	return pgx.ConnectConfig(ctx, config)
}

// Open logs in as Isotope's role, in a database that it makes the first time.
func (o *Operator) Open(ctx context.Context, c client.Client, db *v1alpha1.Database, _ string) (*pgx.Conn, error) {
	var secret corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: db.Name + "-isotope"}, &secret); err != nil {
		return nil, err
	}
	password := string(secret.Data["password"])
	if err := o.make(ctx, c, db, password); err != nil {
		return nil, err
	}
	o.mu.Lock()
	server := o.servers[db.Name]
	o.mu.Unlock()
	return login(ctx, server, v1alpha1.Inside(db.Name, &db.Spec), "isotope", password)
}

func (o *Operator) make(ctx context.Context, c client.Client, db *v1alpha1.Database, password string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.servers[db.Name] != "" {
		return nil
	}
	cluster := &unstructured.Unstructured{}
	cluster.SetGroupVersionKind(schema.GroupVersionKind{Group: "postgresql.cnpg.io", Version: "v1", Kind: "Cluster"})
	if err := c.Get(ctx, client.ObjectKeyFromObject(db), cluster); err != nil {
		return err
	}
	inside := v1alpha1.Inside(db.Name, &db.Spec)
	statements, asked, err := unstructured.NestedStringSlice(cluster.Object, "spec", "bootstrap", "initdb", "postInitApplicationSQL")
	if err != nil {
		return err
	}
	if asked {
		o.first[inside] = statements
	}
	// One that is restored has what its source had. The data is not there: this has no backups.
	statements = o.first[inside]
	server, err := startWithPasswords(o.t) //nolint:contextcheck // It lasts as long as the test, not as this request.
	if err != nil {
		return err
	}
	name := pgx.Identifier{inside}.Sanitize()
	if err := run(ctx, server, "postgres", []string{"create role " + name, "create database " + name + " owner " + name, "revoke all on database " + name + " from public"}); err != nil {
		return err
	}
	if err := run(ctx, server, inside, append(append([]string{"create extension pg_stat_statements"}, statements...), "alter role isotope login password '"+password+"'")); err != nil {
		return err
	}
	o.servers[db.Name] = server
	return nil
}

func run(ctx context.Context, server, database string, statements []string) error {
	conn, err := login(ctx, server, database, "", "")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, statement := range statements {
		if _, err := conn.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// Roles has it look after the roles that Isotope gives and takes a superuser's rights, for as long
// as the test. The client may write what the operator writes.
func (o *Operator) Roles(ctx context.Context, c client.Client) {
	go func() {
		for ; ctx.Err() == nil; time.Sleep(100 * time.Millisecond) {
			all := &unstructured.UnstructuredList{}
			all.SetGroupVersionKind(schema.GroupVersionKind{Group: "postgresql.cnpg.io", Version: "v1", Kind: "DatabaseRoleList"})
			if err := c.List(ctx, all); err != nil {
				continue
			}
			for i := range all.Items {
				role := &all.Items[i]
				text := func(path ...string) string { s, _, _ := unstructured.NestedString(role.Object, path...); return s }
				seen, _, _ := unstructured.NestedInt64(role.Object, "status", "observedGeneration")
				o.mu.Lock()
				server := o.servers[text("spec", "cluster", "name")]
				o.mu.Unlock()
				if server == "" || text("spec", "passwordSecret", "name") != "" {
					continue
				}
				if role.GetDeletionTimestamp() != nil {
					// The real one may be in the middle of a pass that began before. It makes a role that
					// it does not find, and only then lets go.
					_ = run(ctx, server, "postgres", []string{"do $$ begin create role " + pgx.Identifier{text("spec", "name")}.Sanitize() + "; exception when duplicate_object then null; end $$"})
					role.SetFinalizers(nil)
					_ = c.Update(ctx, role)
					continue
				}
				if seen == role.GetGeneration() {
					continue
				}
				if len(role.GetFinalizers()) == 0 {
					role.SetFinalizers([]string{"cnpg.io/deleteRole"})
					if c.Update(ctx, role) != nil {
						continue // It is looked at again.
					}
				}
				rights := " nosuperuser nologin password null"
				if super, _, _ := unstructured.NestedBool(role.Object, "spec", "superuser"); super {
					rights = " superuser login valid until '" + text("spec", "validUntil") + "'"
				}
				applied := run(ctx, server, "postgres", []string{"alter role " + pgx.Identifier{text("spec", "name")}.Sanitize() + rights}) == nil
				role.Object["status"] = map[string]any{"applied": applied, "observedGeneration": role.GetGeneration()}
				_ = c.Status().Update(ctx, role) // It is looked at again.
			}
		}
	}()
}
