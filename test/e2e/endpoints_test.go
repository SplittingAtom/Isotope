//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// clients is where startClient has its pods.
const clients = "e2e-clients"

// startClient starts a pod in another namespace that has an owner's credential for a database, and
// returns a function that runs a statement at one of its endpoints.
func startClient(t *testing.T, c client.Client, name string) func(host, options, statement string) (string, error) {
	t.Helper()
	if err := c.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: clients, Labels: map[string]string{"isotope.splittingatom.io/accept-credentials": "true"}}}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	cred := &v1alpha1.Credential{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "client-" + name}, Spec: v1alpha1.CredentialSpec{
		Database: name, Access: v1alpha1.AccessOwner, Application: &v1alpha1.ApplicationTarget{Namespace: clients, SecretName: name}}}
	within(t, time.Minute, "a credential", func() string { // One of an earlier run may be on its way out.
		if err := c.Create(t.Context(), cred); err != nil {
			return err.Error()
		}
		return ""
	})
	within(t, time.Minute, "the credential to work", func() string {
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(cred), cred); err != nil {
			return err.Error()
		}
		return isReady(&cred.Status.Status, cred.Generation)
	})
	apply := exec.CommandContext(t.Context(), "kubectl", "-n", clients, "apply", "-f", "-")
	apply.Stdin = strings.NewReader(fmt.Sprintf(`
apiVersion: v1
kind: Pod
metadata: {name: client-%[1]s}
spec:
  terminationGracePeriodSeconds: 0
  containers:
    - name: psql
      image: ghcr.io/cloudnative-pg/postgresql:18.6-minimal-trixie
      command: [sleep, "3600"]
      env:
        - {name: PGPASSWORD, valueFrom: {secretKeyRef: {name: %[1]s, key: password}}}
        - {name: PGUSER, valueFrom: {secretKeyRef: {name: %[1]s, key: user}}}
      volumeMounts: [{name: ca, mountPath: /ca}]
  volumes: [{name: ca, secret: {secretName: %[1]s, items: [{key: ca.crt, path: ca.crt}]}}]
`, name))
	if out, err := apply.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	must(t, "-n", clients, "wait", "--for=condition=Ready", "pod/client-"+name, "--timeout=120s")
	t.Cleanup(func() { // What runs in it would go on, and take the machine from other tests.
		_ = exec.CommandContext(context.WithoutCancel(t.Context()), "kubectl", "-n", clients, "delete", "pod", "client-"+name, "--wait=false").Run()
	})
	return func(host, options, statement string) (string, error) {
		return kubectl(t, "-n", clients, "exec", "client-"+name, "--", "psql", "-qAt", "-c", statement,
			fmt.Sprintf("host=%s dbname=%s connect_timeout=5 %s", host, name, options))
	}
}

const verified = "sslmode=verify-full sslrootcert=/ca/ca.crt"

func endpoints(t *testing.T, c client.Client) {
	const name = "stable"
	create := func(name, shape string) {
		t.Helper()
		removeAfter(t, c, name)
		if err := c.Create(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.DatabaseSpec{
			Shape: shape, Preset: "tiny", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}); err != nil {
			t.Fatal(err)
		}
	}
	create(name, "highly-available")
	create("alone", "single")
	poolers := func(name string) int {
		return len(strings.Fields(must(t, "get", "pods", "-l", "cnpg.io/poolerName="+name+"-pooled", "-o", "name")))
	}
	if alone := waitReady(t, c, "alone"); alone.Status.Endpoints.ReadOnly != "" || poolers("alone") != 1 {
		t.Errorf("a single database has %d poolers and endpoints %+v", poolers("alone"), alone.Status.Endpoints)
	}
	first := waitReady(t, c, name).Status.Endpoints
	if first.Pooled != "stable-pooled.iso-e2e.svc" || first.Direct != "stable-rw.iso-e2e.svc" || first.ReadOnly != "stable-ro.iso-e2e.svc" {
		t.Errorf("endpoints %+v", first)
	}
	if n := poolers(name); n != 2 {
		t.Errorf("%d poolers for a highly available database", n)
	}

	query := startClient(t, c, name)
	if out, err := query(first.Pooled, verified, "create table kept (id int)"); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	for _, host := range []string{first.Pooled, first.Direct, first.ReadOnly} {
		if out, err := query(host, "sslmode=disable", "select 1"); err == nil || !strings.Contains(out, "rejects connection") && !strings.Contains(out, "SSL required") && !strings.Contains(out, "TLS required") {
			t.Errorf("%s without TLS: %q, %v", host, out, err)
		}
	}
	if out, err := query(first.ReadOnly, verified, "select pg_is_in_recovery()"); err != nil || out != "t" {
		t.Errorf("the read-only endpoint: %q, %v", out, err)
	}

	// The client keeps using the names it was given at the start.
	writes := 0
	still := func(t *testing.T) {
		t.Helper()
		if now := waitReady(t, c, name).Status.Endpoints; !equality.Semantic.DeepEqual(now, first) {
			t.Errorf("the endpoints are now %+v", now)
		}
		for _, host := range []string{first.Pooled, first.Direct} {
			writes++
			within(t, 30*time.Second, "a write through "+host, func() string {
				if out, err := query(host, verified, "insert into kept values (1)"); err != nil {
					return "got: " + out
				}
				return ""
			})
		}
		// A new primary stores the owner's password under a new salt a moment after it starts, and
		// the pooler refuses one login when that comes between. A client has to connect again.
		within(t, 10*time.Second, fmt.Sprintf("all %d rows", writes), func() string {
			if out, err := query(first.Pooled, verified, "select count(*) from kept"); err != nil || out != fmt.Sprint(writes) {
				return "got: " + out
			}
			return ""
		})
	}
	change := func(t *testing.T, change func(*v1alpha1.DatabaseSpec)) {
		t.Helper()
		var db v1alpha1.Database
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &db); err != nil {
			t.Fatal(err)
		}
		before := db.DeepCopy()
		if last := db.Status.LastOperation; last == nil || last.Phase != v1alpha1.OperationSucceeded {
			t.Errorf("the database is ready, and its last operation is %+v", last)
		}
		change(&db.Spec)
		if err := c.Patch(t.Context(), &db, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
	}
	setting := func(t *testing.T, name, want string) {
		t.Helper()
		within(t, 4*time.Minute, name+" of "+want, func() string {
			out, _ := query(first.Pooled, verified, "show "+name)
			if out != want {
				return "got: " + out
			}
			return ""
		})
	}
	t.Run("failover", func(t *testing.T) {
		before := primary(t, name)
		must(t, "delete", "pod", before, "--wait=false")
		within(t, 2*time.Minute, "another primary", func() string {
			if primary(t, name) == before {
				return "none yet"
			}
			return ""
		})
		still(t)
	})
	t.Run("resize", func(t *testing.T) {
		change(t, func(s *v1alpha1.DatabaseSpec) { s.Preset = "bigger" })
		setting(t, "shared_buffers", "96MB")
		still(t)
	})
	t.Run("stop and start", func(t *testing.T) {
		change(t, func(s *v1alpha1.DatabaseSpec) { s.State = v1alpha1.StateStopped })
		within(t, 3*time.Minute, "the database to stop", func() string {
			var db v1alpha1.Database
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &db); err != nil || db.Status.Phase != v1alpha1.PhaseStopped {
				return "it is " + string(db.Status.Phase)
			}
			return ""
		})
		if pods := must(t, "get", "pods", "-l", "cnpg.io/podRole=instance,cnpg.io/cluster="+name, "-o", "name"); pods != "" {
			t.Errorf("a stopped database still has %s", pods)
		}
		if out, err := query(first.Pooled, verified, "select 1"); err == nil {
			t.Errorf("a stopped database answered %q", out)
		}
		change(t, func(s *v1alpha1.DatabaseSpec) { s.State = v1alpha1.StateRunning })
		still(t)
	})
}
