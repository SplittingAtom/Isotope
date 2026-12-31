package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine/postgres"
)

// credentials issues, rotates and revokes on the database "guarded", and returns every password
// that there was.
func (w *world) credentials(t *testing.T) (secrets []string) {
	const all = "/projects/shop/databases/guarded/credentials"
	create := func(o client.Object) {
		if err := w.kube.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "web"}})
	create(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-shop", Name: "guarded-ca"}, Data: map[string][]byte{"ca.crt": []byte("the authority")}})
	w.must(t, "key-member", "POST", "/projects/shop/databases", `{"name":"guarded","preset":"small","storage":"1Gi","postgres":{"version":"18"}}`, 201)
	// There are no pods here, so this says what the operator would.
	eventually(t, "the cluster", func() string {
		running := &unstructured.Unstructured{}
		running.SetGroupVersionKind(schema.GroupVersionKind{Group: "postgresql.cnpg.io", Version: "v1", Kind: "Cluster"})
		if err := w.kube.Get(t.Context(), client.ObjectKey{Namespace: "iso-shop", Name: "guarded"}, running); err != nil {
			return err.Error()
		}
		if err := unstructured.SetNestedField(running.Object, int64(1), "status", "readyInstances"); err != nil {
			return err.Error()
		}
		if err := w.kube.Status().Update(t.Context(), running); err != nil {
			return err.Error()
		}
		return ""
	})
	password := func(t *testing.T) string {
		t.Helper()
		var s corev1.Secret
		if err := w.kube.Get(t.Context(), client.ObjectKey{Namespace: "web", Name: "orders"}, &s); err != nil {
			return ""
		}
		return string(s.Data["password"])
	}
	works := func(user, password string) bool {
		conn, err := w.server.As(t.Context(), "guarded", user, password)
		if err == nil {
			_ = conn.Close(t.Context())
		}
		return err == nil
	}
	var said strings.Builder
	call := func(t *testing.T, key, method, path, body string, want int) answer {
		t.Helper()
		a := w.must(t, key, method, path, body, want)
		said.WriteString(a.text)
		return a
	}

	t.Run("an application's credential", func(t *testing.T) {
		const orders = `{"name":"orders","access":"read-write","application":{"namespace":"web"}}`
		if a := call(t, "key-member", "POST", all, orders, 422); !strings.Contains(a.text, "does not accept credentials") || a.fields() != "application.namespace" {
			t.Error(a.text)
		}
		for name, why := range map[string]string{"iso-shop": "databases of a project", "kube-system": "belongs to Kubernetes"} {
			if a := call(t, "key-admin", "PUT", "/namespaces/"+name, "", 422); !strings.Contains(a.text, why) {
				t.Error(a.text)
			}
		}
		call(t, "key-admin", "PUT", "/namespaces/web", "", 200)
		if a := call(t, "key-member", "GET", "/namespaces", "", 200); !strings.Contains(a.text, `"web"`) || strings.Contains(a.text, `"default"`) {
			t.Error(a.text)
		}
		call(t, "key-member", "POST", all, orders, 201)
		ready := func(before string) {
			t.Helper()
			eventually(t, "the credential", func() string {
				a := call(t, "key-viewer", "GET", all+"/orders", "", 200)
				if a.at("status.phase") != "Ready" || password(t) == before || !works("cred_orders", password(t)) {
					return "it does not work yet: " + a.text
				}
				return ""
			})
			secrets = append(secrets, password(t))
		}
		ready("")
		if a := call(t, "key-viewer", "GET", all, "", 200); !strings.Contains(a.text, `"secretName":"orders"`) || !strings.Contains(a.text, `"role":"cred_orders"`) {
			t.Error(a.text)
		}
		first := password(t)
		call(t, "key-member", "POST", all+"/orders/rotate", "", 200)
		ready(first)
		if works("cred_orders", first) {
			t.Error("the old password still works")
		}
		if a := call(t, "key-admin", "DELETE", "/namespaces/web", "", 409); !strings.Contains(a.text, "revoke those first") {
			t.Error(a.text)
		}
		call(t, "key-member", "DELETE", all+"/orders", "", 204)
		eventually(t, "it to be gone", func() string {
			if a := w.call(t, "key-member", "GET", all+"/orders", ""); a.status != 404 || works("cred_orders", secrets[1]) {
				return "it is still there: " + a.text
			}
			return ""
		})
		call(t, "key-admin", "DELETE", "/namespaces/web", "", 204)
	})

	t.Run("a person's credential", func(t *testing.T) {
		const personal = "/projects/shop/databases/guarded/personal-credentials"
		// This answer alone may have a password, so it is not among what was said.
		a := w.must(t, "key-member", "POST", personal, `{"access":"read-only"}`, 201)
		user, _ := a.at("user").(string)
		shown, _ := a.at("password").(string)
		if !works(user, shown) || !strings.Contains(a.text, "guarded-pooled.iso-shop.svc") || a.at("external") != false {
			t.Errorf("it does not work: status %d, user %q", a.status, user)
		}
		secrets = append(secrets, shown)
		name, _ := a.at("name").(string)
		if a := call(t, "key-member", "GET", all+"/"+name, "", 200); a.at("person.id") != "member" || a.at("expiresAt") == nil {
			t.Error(a.text)
		}
		if a := call(t, "key-member", "POST", personal, `{"access":"read-only","hours":1000}`, 422); !strings.Contains(a.text, "within 168 hours") {
			t.Error(a.text)
		}
		if a := call(t, "key-member", "POST", all+"/"+name+"/rotate", "", 422); !strings.Contains(a.text, "issue another instead") {
			t.Error(a.text)
		}
		call(t, "key-member", "DELETE", all+"/"+name, "", 204)

		token, _ := w.must(t, "key-member", "POST", "/tokens", `{"name":"helper","limits":{"project":"shop"},"expiresInDays":1}`, 201).at("secret").(string)
		if a := call(t, token, "POST", personal, `{"access":"read-only"}`, 403); !strings.Contains(a.text, "shown to a person only") {
			t.Error(a.text)
		}
	})

	t.Run("a superuser", func(t *testing.T) {
		const become = "/projects/shop/databases/guarded/superuser-credentials"
		w.server.Roles(t.Context(), w.kube)
		for key, want := range map[string]int{"key-member": 403, "key-owner": 403, "key-viewer": 403} {
			call(t, key, "POST", become, `{"database":"guarded"}`, want)
		}
		for asked, want := range map[string]string{`{"database":"garded"}`: `give the name of the database, \"guarded\"`, `{"database":"guarded","hours":25}`: "24", `{}`: "database"} {
			if a := call(t, "key-admin", "POST", become, asked, 422); !strings.Contains(a.text, want) {
				t.Errorf("%s: %s", asked, a.text)
			}
		}
		token, _ := w.must(t, "key-admin", "POST", "/tokens", `{"name":"program","limits":{"project":"shop"},"expiresInDays":1}`, 201).at("secret").(string)
		call(t, token, "POST", become, `{"database":"guarded"}`, 403)

		login := func(user, password string) *pgx.Conn {
			t.Helper()
			conn, err := w.server.As(t.Context(), "guarded", user, password)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(t.Context())) })
			return conn
		}
		super := func(conn *pgx.Conn) (is bool, err error) {
			err = conn.QueryRow(t.Context(), "select current_setting('is_superuser')::bool").Scan(&is)
			return is, err
		}
		a := w.must(t, "key-admin", "POST", become, `{"database":"guarded","hours":2}`, 201)
		user, _ := a.at("user").(string)
		shown, _ := a.at("password").(string)
		secrets = append(secrets, shown)
		if a.at("access") != "superuser" {
			t.Errorf("the access is %v", a.at("access"))
		}
		conn := login(user, shown)
		if is, err := super(conn); err != nil || !is {
			t.Errorf("a superuser: %t, %v", is, err)
		}
		if _, err := conn.Exec(t.Context(), "create table made_by_a_superuser (x int)"); err != nil {
			t.Error(err)
		}
		// Its end, before its time.
		name, _ := a.at("name").(string)
		call(t, "key-admin", "DELETE", all+"/"+name, "", 204)
		eventually(t, "it to be gone", func() string {
			if a := w.call(t, "key-admin", "GET", all+"/"+name, ""); a.status != 404 {
				return "it is still there: " + a.text
			}
			return ""
		})
		if works(user, shown) || conn.Ping(t.Context()) == nil {
			t.Error("the password or a session still works")
		}

		// And by its time, with a session that is open.
		verifier, err := postgres.New().Verifier("by the clock")
		if err != nil {
			t.Fatal(err)
		}
		short := &v1alpha1.Credential{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-shop", Name: "superuser-short"}, Spec: v1alpha1.CredentialSpec{Database: "guarded", Access: v1alpha1.AccessSuperuser,
			Person: &v1alpha1.PersonTarget{UserID: "admin", ExpiresAt: metav1.NewTime(time.Now().Add(6 * time.Second)), Verifier: verifier}}}
		create(short)
		eventually(t, "it to work", func() string {
			if err := w.kube.Get(t.Context(), client.ObjectKeyFromObject(short), short); err != nil || short.Status.Phase != v1alpha1.PhaseReady {
				return fmt.Sprintf("%+v, %v", short.Status, err)
			}
			return ""
		})
		conn = login("cred_superuser-short", "by the clock")
		eventually(t, "it to end", func() string {
			if conn.Ping(t.Context()) == nil || works("cred_superuser-short", "by the clock") {
				return "it goes on"
			}
			return ""
		})
		eventually(t, "the roles of both to be gone, and to stay away", func() string {
			var left, known int
			database, err := w.server.Open(t.Context(), w.kube, &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-shop", Name: "guarded"}}, "")
			if err != nil {
				return err.Error()
			}
			defer func() { _ = database.Close(t.Context()) }()
			if err := database.QueryRow(t.Context(), "select count(*) from pg_roles where starts_with(rolname, 'cred_superuser-')").Scan(&left); err != nil {
				return err.Error()
			}
			var resources cnpgv1.DatabaseRoleList
			if err := w.kube.List(t.Context(), &resources, client.InNamespace("iso-shop")); err != nil {
				return err.Error()
			}
			for _, r := range resources.Items {
				if strings.HasPrefix(r.Spec.Name, "cred_superuser-") {
					known++
				}
			}
			if left+known > 0 {
				return fmt.Sprintf("%d roles, and %d resources of the operator", left, known)
			}
			return ""
		})
		long := short.DeepCopy()
		long.ObjectMeta = metav1.ObjectMeta{Namespace: "iso-shop", Name: "superuser-long"}
		long.Spec.Person.ExpiresAt = metav1.NewTime(time.Now().Add(25 * time.Hour))
		if err := w.kube.Create(t.Context(), long); err == nil || !strings.Contains(err.Error(), "within 24 hours") {
			t.Errorf("for more than a day: %v", err)
		}
		long.Spec.Person, long.Spec.Application = nil, &v1alpha1.ApplicationTarget{Namespace: "web", SecretName: "root"}
		if err := w.kube.Create(t.Context(), long); err == nil || !strings.Contains(err.Error(), "only a person can be a superuser") {
			t.Errorf("for an application: %v", err)
		}

		// The history of the database and the audit trail have both, once.
		eventually(t, "the records", func() string {
			history, audit := w.must(t, "key-member", "GET", "/projects/shop/operations?database=guarded&limit=100", "", 200).text, w.must(t, "key-admin", "GET", "/audit?limit=200", "", 200).text
			for text, in := range map[string]string{
				`"type":"superuser"`: history, name + " ends at ": history, "superuser-short ends at ": history,
				name + " was revoked before its time": history, "The time of the superuser credential superuser-short was over": history,
				`"action":"issue-superuser-credential"`: audit, `"action":"end-superuser-credential"`: audit,
			} {
				if !strings.Contains(in, text) {
					return "there is no " + text
				}
			}
			if n := strings.Count(audit, `"action":"end-superuser-credential"`); n != 1 {
				return fmt.Sprintf("the end is in the audit trail %d times", n)
			}
			return ""
		})
	})

	if t.Failed() || len(secrets) != 4 {
		t.Fatalf("there were %d passwords", len(secrets))
	}
	var kept v1alpha1.CredentialList
	if err := w.kube.List(t.Context(), &kept); err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(kept)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if secret == "" || strings.Contains(said.String()+string(text), secret) {
			t.Error("a password is in an answer, or in a resource")
		}
	}
	return secrets
}
