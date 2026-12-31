//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// machine is a computer outside the cluster, with an address of its own.
type machine struct{ name, address string }

func startMachine(t *testing.T, name, certificate string) machine {
	t.Helper()
	docker := func(ctx context.Context, args ...string) string {
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v: %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	name = "isotope-e2e-" + name
	_ = exec.CommandContext(t.Context(), "docker", "rm", "-f", name).Run() // Of an interrupted run.
	docker(t.Context(), "run", "-d", "--name", name, "--network", "kind", "--entrypoint", "sleep", "ghcr.io/cloudnative-pg/postgresql:18.6-minimal-trixie", "3600")
	t.Cleanup(func() { docker(context.WithoutCancel(t.Context()), "rm", "-f", name) })
	docker(t.Context(), "cp", certificate, name+":/tmp/ca.crt")
	return machine{name, docker(t.Context(), "inspect", "-f", "{{.NetworkSettings.Networks.kind.IPAddress}}", name)}
}

// ask connects to host at the address of the ingress, as DNS would have it.
func (m machine) ask(t *testing.T, host, port, ingress, name, password, options string) (string, error) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "docker", "exec", "-e", "PGPASSWORD="+password, m.name, "psql", "-qAt", "-c", "select current_database()",
		fmt.Sprintf("host=%s hostaddr=%s port=%s user=%s dbname=%s connect_timeout=5 %s", host, ingress, port, name, name, options)).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func external(t *testing.T, c client.Client) {
	const name = "outside"
	removeAfter(t, c, name)
	const strict = "sslmode=verify-full sslrootcert=/tmp/ca.crt"
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.DatabaseSpec{
		Shape: "single", Preset: "tiny", Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	if err := c.Create(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if e := waitReady(t, c, name).Status.Endpoints; e.External != "" {
		t.Fatalf("a new database is open to the outside at %s", e.External)
	}
	secret := func(secret, key string) string {
		return must(t, "get", "secret", secret, "-o", `go-template={{index .data "`+key+`" | base64decode}}`)
	}
	certificate := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(certificate, []byte(secret(name+"-ca", "ca.crt")), 0o644); err != nil {
		t.Fatal(err)
	}
	password := secret(name+"-app", "password")
	near, far := startMachine(t, "near", certificate), startMachine(t, "far", certificate)
	ingress := must(t, "-n", "iso-traefik", "get", "pods", "-l", "app=traefik", "-o", "jsonpath={.items[0].status.hostIP}")
	host, port := name+"."+strings.TrimPrefix(namespace, "iso-")+"."+externalDomain, externalPort

	expose := func(e v1alpha1.Exposure) error {
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), db); err != nil {
			t.Fatal(err)
		}
		before := db.DeepCopy()
		db.Spec.Exposure = e
		return c.Patch(t.Context(), db, client.MergeFrom(before))
	}
	reaches := func(m machine, options string) {
		t.Helper()
		within(t, time.Minute, m.name+" to connect", func() string {
			if out, err := m.ask(t, host, port, ingress, name, password, options); err != nil || out != name {
				return fmt.Sprint(out, err)
			}
			return ""
		})
	}
	refused := func(m machine, options string) {
		t.Helper()
		within(t, 30*time.Second, m.name+" to be refused", func() string {
			if out, err := m.ask(t, host, port, ingress, name, password, options); err == nil {
				return "it got " + out
			}
			return ""
		})
	}

	if err := expose(v1alpha1.Exposure{External: true}); err == nil || !strings.Contains(err.Error(), "at least one entry in allowedAddresses") {
		t.Errorf("open to nobody in particular: %v", err)
	}
	if err := expose(v1alpha1.Exposure{External: true, AllowedAddresses: []string{near.address + "/32"}}); err != nil {
		t.Fatal(err)
	}
	reaches(near, strict) // And so the certificate names the host outside.
	if e := waitReady(t, c, name).Status.Endpoints; e.External != host+":"+port {
		t.Errorf("the address from outside is %q", e.External)
	}
	refused(far, strict)
	refused(near, "sslmode=disable")
	// Desktop tools keep a connection open and do nothing with it. Traefik's own timeouts are a minute.
	if out, err := exec.CommandContext(t.Context(), "docker", "exec", "-e", "PGPASSWORD="+password, near.name, "psql", "-qAt", "-v", "ON_ERROR_STOP=1",
		"-c", "select 1", "-c", `\! sleep 75`, "-c", "select 2",
		fmt.Sprintf("host=%s hostaddr=%s port=%s user=%s dbname=%s %s", host, ingress, port, name, name, strict)).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "1\n2" {
		t.Errorf("a connection that was idle for 75 seconds: %v: %s", err, out)
	}

	if err := expose(v1alpha1.Exposure{External: true, AllowedAddresses: []string{far.address + "/32"}}); err != nil {
		t.Fatal(err)
	}
	reaches(far, strict)
	refused(near, strict)

	if err := expose(v1alpha1.Exposure{}); err != nil {
		t.Fatal(err)
	}
	refused(far, strict)
	within(t, time.Minute, "the way in to be gone", func() string {
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), db); err != nil || db.Status.Endpoints.External != "" {
			return fmt.Sprint(db.Status.Endpoints, err)
		}
		return must(t, "get", "ingressroutetcps,middlewaretcps", "-o", "name")
	})
}
