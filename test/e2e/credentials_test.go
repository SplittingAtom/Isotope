//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
)

// forwarded is a connection that ends the kubectl that carries it.
type forwarded struct {
	net.Conn
	stop func()
}

func (f forwarded) Close() error { defer f.stop(); return f.Conn.Close() }

var listening = regexp.MustCompile(`127\.0\.0\.1:(\d+) ->`)

// forward reaches a service or a pod from outside the cluster, where these tests' controller is.
func forward(ctx context.Context, _, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	target := "service/" + strings.Split(host, ".")[0]
	if net.ParseIP(host) != nil {
		pod, err := exec.CommandContext(ctx, "kubectl", "-n", namespace, "get", "pods", "--field-selector", "status.podIP="+host, "-o", "name").Output()
		if err != nil {
			return nil, err
		}
		target = strings.TrimSpace(string(pod))
	}
	running, stop := context.WithCancel(context.WithoutCancel(ctx))
	command := exec.CommandContext(running, "kubectl", "-n", namespace, "port-forward", "--address", "127.0.0.1", target, ":"+port)
	out, err := command.StdoutPipe()
	if err == nil {
		err = command.Start()
	}
	if err != nil {
		stop()
		return nil, err
	}
	end := func() { stop(); _ = command.Wait() }
	line, _ := bufio.NewReader(out).ReadString('\n')
	at := listening.FindStringSubmatch(line)
	if at == nil {
		end()
		return nil, errors.New("kubectl does not forward to " + target)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:"+at[1])
	if err != nil {
		end()
		return nil, err
	}
	return forwarded{conn, end}, nil
}

// onlyWithCredential shows who gets to a database over the network, for which a password is not
// needed: Postgres and PgBouncer answer that one is missing.
func onlyWithCredential(t *testing.T, c client.Client, name, holder string) {
	namespaces := map[string]bool{"e2e-apps": true, "e2e-later": false, "e2e-never": false, namespace: false}
	addresses := []string{}
	for _, pods := range []string{"cnpg.io/podRole=instance,cnpg.io/cluster=" + name, "cnpg.io/poolerName=" + name + "-pooled"} {
		addresses = append(addresses, strings.Fields(must(t, "get", "pods", "-l", pods, "-o", "jsonpath={.items[*].status.podIP}"))...)
	}
	pod := func(in string) string {
		if in == "e2e-apps" {
			return holder
		}
		return "knocks-" + name
	}
	for in := range namespaces {
		if in == "e2e-apps" {
			continue
		}
		if in != namespace {
			if err := c.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: in, Labels: map[string]string{"isotope.splittingatom.io/accept-credentials": "true"}}}); err != nil && !apierrors.IsAlreadyExists(err) {
				t.Fatal(err)
			}
		}
		_, _ = kubectl(t, "-n", in, "delete", "pod", pod(in), "--ignore-not-found")
		must(t, "-n", in, "run", pod(in), "--image=ghcr.io/cloudnative-pg/postgresql:18.6-minimal-trixie", "--overrides", `{"spec":{"terminationGracePeriodSeconds":0}}`, "--command", "--", "sleep", "3600")
		must(t, "-n", in, "wait", "--for=condition=Ready", "pod/"+pod(in), "--timeout=120s")
		t.Cleanup(func() {
			_ = exec.CommandContext(context.WithoutCancel(t.Context()), "kubectl", "-n", in, "delete", "pod", pod(in), "--wait=false").Run()
		})
	}
	reaches := func(in, address, port string) bool {
		_, err := kubectl(t, "-n", in, "exec", pod(in), "--", "timeout", "3", "bash", "-c", "exec 3<>/dev/tcp/"+address+"/"+port)
		return err == nil
	}
	as := func(what string) {
		t.Helper()
		var all sync.WaitGroup // A refusal is a silence of three seconds.
		for in, may := range namespaces {
			for _, address := range addresses {
				all.Go(func() {
					for deadline := time.Now().Add(30 * time.Second); reaches(in, address, "5432") != may; {
						if time.Now().After(deadline) {
							t.Errorf("%s: that %s gets to %s is %t", what, in, address, !may)
							return
						}
					}
				})
				for _, port := range []string{"8000", "9187", "9127"} {
					all.Go(func() {
						if reaches(in, address, port) {
							t.Errorf("%s: %s gets to port %s of %s", what, in, port, address)
						}
					})
				}
			}
		}
		all.Wait()
	}
	as("before")
	later := func(n string) *v1alpha1.Credential {
		cred := &v1alpha1.Credential{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name + "-" + n}, Spec: v1alpha1.CredentialSpec{
			Database: name, Access: v1alpha1.AccessReadOnly, Application: &v1alpha1.ApplicationTarget{Namespace: "e2e-later", SecretName: name + "-" + n}}}
		if err := c.Create(t.Context(), cred); err != nil {
			t.Fatal(err)
		}
		return cred
	}
	one, two := later("one"), later("two")
	namespaces["e2e-later"] = true
	as("with a credential")
	if err := c.Delete(t.Context(), one); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Second)
	as("with one of two left")
	if err := c.Delete(t.Context(), two); err != nil {
		t.Fatal(err)
	}
	namespaces["e2e-later"] = false
	as("with none left")
}

// credentials are used here as an application does: by a pod in another namespace, that has
// nothing but the Secret.
func credentials(t *testing.T, c client.Client) {
	const apps = "e2e-apps"
	in := func(t *testing.T, args ...string) (string, error) {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "kubectl", append([]string{"-n", apps}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	_ = c.Delete(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: apps}})
	within(t, 2*time.Minute, "a new namespace", func() string {
		if err := c.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: apps, Labels: map[string]string{"isotope.splittingatom.io/accept-credentials": "true"}}}); err != nil {
			return err.Error()
		}
		return ""
	})
	t.Cleanup(func() {
		_ = c.Delete(context.WithoutCancel(t.Context()), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: apps}})
	})

	for _, major := range []string{"18", "19"} {
		t.Run(major, func(t *testing.T) {
			t.Parallel()
			name := "guarded-" + major
			removeAfter(t, c, name)
			if err := c.Create(t.Context(), &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: v1alpha1.DatabaseSpec{
				Preset: "tiny", ReadReplicas: 1, Storage: resource.MustParse("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: major,
					Parameters: map[string]string{"log_statement": "all", "log_min_duration_statement": "0"}}}}); err != nil {
				t.Fatal(err)
			}
			waitReady(t, c, name)
			if out, err := sql(t, name, "create table notes (id serial, body text)"); err != nil {
				t.Fatalf("%s: %v", out, err)
			}
			get := func(t *testing.T, o *v1alpha1.Credential) *v1alpha1.Credential {
				t.Helper()
				if err := c.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
					t.Fatal(err)
				}
				return o
			}
			issue := func(t *testing.T, short string, access v1alpha1.Access, person *v1alpha1.PersonTarget) *v1alpha1.Credential {
				t.Helper()
				o := &v1alpha1.Credential{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: short + "-" + major}, Spec: v1alpha1.CredentialSpec{Database: name, Access: access, Person: person}}
				if person == nil {
					o.Spec.Application = &v1alpha1.ApplicationTarget{Namespace: apps, SecretName: o.Name}
				}
				if err := c.Create(t.Context(), o); err != nil {
					t.Fatal(err)
				}
				within(t, time.Minute, o.Name, func() string { return isReady(&get(t, o).Status.Status, o.Generation) })
				return o
			}
			// A pod per credential, whose environment is its Secret.
			run := func(t *testing.T, secret string) {
				t.Helper()
				if out, err := in(t, "run", secret, "--image=ghcr.io/cloudnative-pg/postgresql:18.6-minimal-trixie", "--overrides",
					fmt.Sprintf(`{"spec":{"terminationGracePeriodSeconds":0,"containers":[{"name":"app","image":"ghcr.io/cloudnative-pg/postgresql:18.6-minimal-trixie","command":["sleep","3600"],"volumeMounts":[{"name":"db","mountPath":"/db"}]}],"volumes":[{"name":"db","secret":{"secretName":%q}}]}}`, secret)); err != nil {
					t.Fatalf("%s: %v", out, err)
				}
				if out, err := in(t, "wait", "--for=condition=Ready", "pod/"+secret, "--timeout=120s"); err != nil {
					t.Fatalf("%s: %v", out, err)
				}
			}
			query := func(t *testing.T, pod, uri, statement string) (string, error) {
				t.Helper()
				return in(t, "exec", pod, "--", "sh", "-c", `psql "$(cat /db/$0)&connect_timeout=5" -v ON_ERROR_STOP=1 -qAt -c "$1"`, uri, statement)
			}
			works := func(t *testing.T, pod, uri, statement, want string) {
				t.Helper()
				if out, err := query(t, pod, uri, statement); err != nil || out != want {
					t.Errorf("%s with %s: %s: got %q, %v; want %q", pod, uri, statement, out, err, want)
				}
			}
			writer, reader, owner := issue(t, "writer", v1alpha1.AccessReadWrite, nil), issue(t, "reader", v1alpha1.AccessReadOnly, nil), issue(t, "owner", v1alpha1.AccessOwner, nil)
			for _, o := range []*v1alpha1.Credential{writer, reader, owner} {
				run(t, o.Name)
			}
			works(t, writer.Name, "uri", "insert into notes (body) values ('one'); select count(*) from notes", "1")
			works(t, reader.Name, "uri", "select body from notes", "one")
			works(t, reader.Name, "read-only-uri", "select pg_is_in_recovery()", "t")
			works(t, owner.Name, "uri", "create table made (x int); select tableowner from pg_tables where tablename = 'made'", name)
			works(t, reader.Name, "uri", "select count(*) from made", "0")
			if out, err := query(t, reader.Name, "uri", "delete from notes"); err == nil || !strings.Contains(out, "permission denied") {
				t.Errorf("a reader deletes: %q, %v", out, err)
			}
			if out, err := in(t, "exec", reader.Name, "--", "sh", "-c", `PGPASSWORD=$(cat /db/password) psql "host=$(cat /db/host) port=$(cat /db/port) user=$(cat /db/user) dbname=$(cat /db/database) sslmode=verify-full sslrootcert=/db/ca.crt" -qAt -c "select 1"`); err != nil || out != "1" {
				t.Errorf("with the certificate checked: %q, %v", out, err)
			}

			t.Run("only a namespace with a credential gets in", func(t *testing.T) {
				if major != "18" {
					return
				}
				onlyWithCredential(t, c, name, reader.Name)
			})

			t.Run("rotated", func(t *testing.T) {
				old, err := in(t, "get", "secret", writer.Name, "-o", "jsonpath={.metadata.uid}")
				if err != nil {
					t.Fatal(err)
				}
				changed := get(t, writer).DeepCopy()
				changed.Spec.Rotation++
				if err := c.Patch(t.Context(), changed, client.MergeFrom(writer)); err != nil {
					t.Fatal(err)
				}
				within(t, time.Minute, "the rotation", func() string {
					if get(t, writer).Status.ObservedRotation != 1 {
						return "it is not done"
					}
					return ""
				})
				if now, err := in(t, "get", "secret", writer.Name, "-o", "jsonpath={.metadata.uid}"); err != nil || now != old {
					t.Errorf("another Secret: %q, %v", now, err)
				}
				// The pod still has the old password, until Kubernetes renews the files.
				if out, err := in(t, "delete", "pod", writer.Name); err != nil {
					t.Fatalf("%s: %v", out, err)
				}
				run(t, writer.Name)
				within(t, 30*time.Second, "the new password", func() string {
					if out, err := query(t, writer.Name, "uri", "insert into notes (body) values ('two')"); err != nil {
						return "got: " + out
					}
					return ""
				})
				works(t, reader.Name, "uri", "select count(*) from notes", "2")
			})

			t.Run("revoked, with sessions on both servers", func(t *testing.T) {
				sleeping := make(chan string, 2)
				for _, uri := range []string{"uri", "read-only-uri"} {
					go func() {
						out, err := query(t, owner.Name, uri, "select pg_sleep(120)")
						sleeping <- fmt.Sprintf("%s: %s, %v", uri, out, err)
					}()
				}
				sessions := func(pod string) string {
					return must(t, "exec", pod, "-c", "postgres", "--", "psql", "-qAt", "-c", "select count(*) from pg_stat_activity where query like 'select pg_sleep%' and state = 'active'")
				}
				within(t, 30*time.Second, "both sessions", func() string {
					if one, two := sessions(name+"-1"), sessions(name+"-2"); one != "1" || two != "1" {
						return fmt.Sprintf("there are %s and %s", one, two)
					}
					return ""
				})
				began := time.Now()
				if err := c.Delete(t.Context(), owner); err != nil {
					t.Fatal(err)
				}
				for range 2 {
					select {
					case ended := <-sleeping:
						if !strings.HasSuffix(ended, "exit status 2") {
							t.Errorf("it ended by itself: %s", ended)
						}
					case <-time.After(time.Minute):
						t.Fatal("a session goes on")
					}
				}
				t.Logf("both sessions ended after %s", time.Since(began).Round(100*time.Millisecond))
				within(t, time.Minute, "it to be gone", func() string {
					if err := c.Get(t.Context(), client.ObjectKeyFromObject(owner), owner); !apierrors.IsNotFound(err) {
						return "it is still there"
					}
					return ""
				})
				for _, uri := range []string{"uri", "read-only-uri"} {
					if out, err := query(t, owner.Name, uri, "select 1"); err == nil {
						t.Errorf("%s still works: %q", uri, out)
					}
				}
				if out, err := in(t, "get", "secret", owner.Name); err == nil || !strings.Contains(out, "NotFound") {
					t.Errorf("the Secret: %q, %v", out, err)
				}
				works(t, reader.Name, "uri", "select count(*) from made", "0") // What it made stays, and so do the others.
				works(t, writer.Name, "uri", "select count(*) from notes", "2")
			})

			t.Run("statements that Isotope runs for people", func(t *testing.T) {
				e, db := postgres.New(postgres.WithDialer(forward)), waitReady(t, c, name)
				run := func(access v1alpha1.Access, statement string) (engine.Result, error) {
					return e.Run(t.Context(), c, db, engine.Statement{Text: statement, Access: access, Rows: 1, Timeout: 5 * time.Second})
				}
				began := time.Now()
				r, err := run(v1alpha1.AccessReadOnly, "select body from notes order by id")
				if err != nil || len(r.Rows) != 1 || !r.Cut {
					t.Fatalf("%+v, %v", r, err)
				}
				t.Logf("a statement takes %s in all, and %s to run", time.Since(began).Round(time.Millisecond), r.Took)
				var wrong *engine.SQLError
				if _, err := run(v1alpha1.AccessReadOnly, "delete from notes"); !errors.As(err, &wrong) || wrong.Kind != engine.NotAllowed {
					t.Errorf("a change without the right to make it: %v", err)
				}
				if r, err := run(v1alpha1.AccessReadWrite, "update notes set body = body"); err != nil || r.Count != 2 {
					t.Errorf("%+v, %v", r, err)
				}
				if _, err := run(v1alpha1.AccessReadOnly, "select pg_sleep(60)"); !errors.As(err, &wrong) || wrong.Kind != engine.TooLong {
					t.Errorf("one that takes too long: %v", err)
				}
				if tables, err := e.Tables(t.Context(), c, db, "", "notes", 10); err != nil || len(tables) != 1 || len(tables[0].Columns) != 2 {
					t.Errorf("%+v, %v", tables, err)
				}
				if out, err := sql(t, name, "select count(*) from pg_roles where rolname like 'isotope_sql%'"); err != nil || out != "0" {
					t.Errorf("roles that are left: %s, %v", out, err)
				}
			})

			t.Run("a person's, until its time", func(t *testing.T) {
				const password = "only-in-this-test"
				verifier, err := postgres.New().Verifier(password)
				if err != nil {
					t.Fatal(err)
				}
				until := time.Now().Add(20 * time.Second)
				o := issue(t, "person", v1alpha1.AccessReadOnly, &v1alpha1.PersonTarget{UserID: "ada", ExpiresAt: metav1.NewTime(until), Verifier: verifier})
				login := func() (string, error) {
					return in(t, "exec", reader.Name, "--", "psql", fmt.Sprintf("postgresql://%s:%s@%s-pooled.%s.svc:5432/%s?sslmode=require&connect_timeout=5", o.Status.Role, password, name, namespace, name), "-qAt", "-c", "select count(*) from notes")
				}
				if out, err := login(); err != nil || out != "2" {
					t.Errorf("got %q, %v", out, err)
				}
				time.Sleep(time.Until(until) + 5*time.Second)
				if out, err := login(); err == nil {
					t.Errorf("it still works: %q", out)
				}
				if err := c.Get(t.Context(), client.ObjectKeyFromObject(o), o); !apierrors.IsNotFound(err) {
					t.Errorf("it is still there: %v", err)
				}
			})

			t.Run("a superuser's, until its time, with a session that is open", func(t *testing.T) {
				const password = "only-in-this-test"
				verifier, err := postgres.New().Verifier(password)
				if err != nil {
					t.Fatal(err)
				}
				until := time.Now().Add(40 * time.Second)
				o := issue(t, "root", v1alpha1.AccessSuperuser, &v1alpha1.PersonTarget{UserID: "ada", ExpiresAt: metav1.NewTime(until), Verifier: verifier})
				t.Logf("it worked after %s", time.Since(until.Add(-40*time.Second)).Round(100*time.Millisecond))
				login := func(statement string) (string, error) {
					return in(t, "exec", reader.Name, "--", "psql", fmt.Sprintf("postgresql://%s:%s@%s-pooled.%s.svc:5432/%s?sslmode=require&connect_timeout=5", o.Status.Role, password, name, namespace, name), "-qAt", "-c", statement)
				}
				if out, err := login("create table left_behind as select current_setting('is_superuser') as super; select super from left_behind"); err != nil || out != "on" {
					t.Errorf("got %q, %v", out, err)
				}
				ended := make(chan error, 1)
				go func() {
					_, err := login("select pg_sleep(120)")
					ended <- err
				}()
				select {
				case err := <-ended:
					if err == nil || time.Now().Before(until) {
						t.Errorf("the session ended %s before its time: %v", time.Until(until), err)
					}
					t.Logf("the session ended %s after its time", time.Since(until).Round(100*time.Millisecond))
				case <-time.After(90 * time.Second):
					t.Error("the session goes on")
				}
				within(t, 30*time.Second, "it to be gone", func() string {
					if err := c.Get(t.Context(), client.ObjectKeyFromObject(o), o); !apierrors.IsNotFound(err) {
						return fmt.Sprintf("%+v, %v", o.Status, err)
					}
					return ""
				})
				if out, err := login("select 1"); err == nil {
					t.Errorf("it still works: %q", out)
				}
				if out := must(t, "exec", primary(t, name), "-c", "postgres", "--", "psql", "-qAt", "-d", name, "-c", "select tableowner, (select string_agg(rolname, ',') from pg_roles where rolsuper) from pg_tables where tablename = 'left_behind'"); out != name+"|postgres" {
					t.Errorf("the owner of what it made, and the superusers there are: %s", out)
				}
				if left := must(t, "get", "databaseroles.postgresql.cnpg.io", "-o", "name"); strings.Contains(left, "root-"+major) {
					t.Errorf("a resource is left: %s", left)
				}
			})

			secret, err := in(t, "get", "secret", reader.Name, "-o", "go-template={{.data.password | base64decode}}")
			if err != nil || len(secret) < 20 {
				t.Fatalf("no password to look for: %v", err)
			}
			if strings.Contains(logged.String(), secret) {
				t.Error("a password is in the log")
			}
			if out := must(t, "exec", name+"-1", "-c", "postgres", "--", "psql", "-qAt", "-d", name, "-c", "select string_agg(userid::regrole || ': ' || split_part(query, 'SCRAM', 1), '; ') filter (where query like '%SCRAM-SHA%'), count(*) > 5 from pg_stat_statements"); out != "|t" {
				t.Errorf("verifiers in the statistics, and whether there are statements: %s", out)
			}
			for _, pod := range []string{name + "-1", name + "-2"} {
				out := must(t, "logs", pod, "-c", "postgres")
				if pod == name+"-1" && !strings.Contains(out, "from notes") {
					t.Errorf("the log of %s has no statements, so this shows nothing", pod)
				}
				for line := range strings.Lines(out) {
					for _, hidden := range []string{secret, "SCRAM-SHA-256$"} {
						if at := strings.Index(line, hidden); at >= 0 {
							t.Errorf("a password or its verifier is in the log of %s, after: %s", pod, line[:at])
						}
					}
				}
			}
		})
	}
}
