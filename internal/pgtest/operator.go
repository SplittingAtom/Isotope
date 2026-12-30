package pgtest

import (
	"context"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// Operator stands in for CloudNativePG where only Kubernetes' API runs: it makes databases in
// one real server, with the statements their Cluster has for that and the password in the
// Secret. Its Open logs in as Isotope's role, and its URL is the server's, as the superuser.
type Operator struct {
	URL  string
	mu   sync.Mutex
	made map[string]bool
}

// StartOperator returns one that lasts as long as the test.
func StartOperator(t *testing.T) *Operator {
	t.Helper()
	return &Operator{URL: StartWithPasswords(t), made: map[string]bool{}}
}

// As logs in to a database of the server.
func (o *Operator) As(ctx context.Context, database, user, password string) (*pgx.Conn, error) {
	config, err := pgx.ParseConfig(o.URL)
	if err != nil {
		return nil, err
	}
	config.Database = database
	if user != "" {
		config.User, config.Password = user, password
	}
	return pgx.ConnectConfig(ctx, config)
}

// Open logs in as Isotope's role, in a database that it makes the first time.
func (o *Operator) Open(ctx context.Context, c client.Client, db *v1alpha1.Database, _ string) (*pgx.Conn, error) {
	var secret corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: db.Name + "-isotope"}, &secret); err != nil {
		return nil, err
	}
	password := string(secret.Data["password"])
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.made[db.Name] {
		if err := o.make(ctx, c, db, password); err != nil {
			return nil, err
		}
		o.made[db.Name] = true
	}
	return o.As(ctx, db.Name, "isotope", password)
}

func (o *Operator) make(ctx context.Context, c client.Client, db *v1alpha1.Database, password string) error {
	cluster := &unstructured.Unstructured{}
	cluster.SetGroupVersionKind(schema.GroupVersionKind{Group: "postgresql.cnpg.io", Version: "v1", Kind: "Cluster"})
	if err := c.Get(ctx, client.ObjectKeyFromObject(db), cluster); err != nil {
		return err
	}
	statements, _, err := unstructured.NestedStringSlice(cluster.Object, "spec", "bootstrap", "initdb", "postInitApplicationSQL")
	if err != nil {
		return err
	}
	name := pgx.Identifier{db.Name}.Sanitize()
	if err := o.run(ctx, "postgres", []string{"create role " + name, "create database " + name + " owner " + name, "revoke all on database " + name + " from public"}); err != nil {
		return err
	}
	return o.run(ctx, db.Name, append(statements, "alter role isotope login password '"+password+"'"))
}

func (o *Operator) run(ctx context.Context, database string, statements []string) error {
	conn, err := o.As(ctx, database, "", "")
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
