package controller_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/controller"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/engine/postgres"
	"github.com/splittingatom/isotope/internal/kubetest"
	"github.com/splittingatom/isotope/internal/pgtest"
	"github.com/splittingatom/isotope/internal/project"
)

// admits waits until exactly these namespaces get to Postgres, at the instances and the pooler.
func admits(t *testing.T, c client.Client, db *v1alpha1.Database, want ...string) {
	t.Helper()
	for _, name := range []string{db.Name, db.Name + ".pooled"} {
		eventually(t, "the policy "+name, func() string {
			var policy networkingv1.NetworkPolicy
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: db.Namespace, Name: name}, &policy); err != nil {
				return err.Error()
			}
			for _, rule := range policy.Spec.Ingress {
				if from := rule.From[0].NamespaceSelector; from != nil && len(rule.Ports) == 1 && rule.Ports[0].Port.IntValue() == 5432 {
					if got := from.MatchExpressions[0].Values; !slices.Equal(got, want) {
						return fmt.Sprintf("it admits %v, and not %v", got, want)
					}
					return ""
				}
			}
			return "it admits nobody"
		})
	}
}

// The roles are in a real Postgres, which stands in for the database's own.
func TestCredentials(t *testing.T) {
	cluster := kubetest.StartWithAdmission(t)
	c, server := cluster.Client, pgtest.StartOperator(t)
	if err := cnpgv1.AddToScheme(c.Scheme()); err != nil {
		t.Fatal(err)
	}
	startController(t, cluster.AsController(t), webhook.NewServer(webhook.Options{Host: cluster.Webhooks.LocalServingHost, Port: cluster.Webhooks.LocalServingPort, CertDir: cluster.Webhooks.LocalServingCertDir}),
		func(o *controller.Options) {
			o.Engines = engine.NewSet(postgres.New(postgres.WithConnection(server.Open), postgres.WithNamespaces(postgres.Namespaces{Isotope: "isotope-system"})))
			o.Limits.MaxCredentialHours = number(24)
		})
	quotaCounting(t, c)
	waitForPresets(t, c)
	workingStore(t, c)
	create := func(t *testing.T, o client.Object) {
		t.Helper()
		if err := c.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	p := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "apps"}, Spec: v1alpha1.ProjectSpec{ObjectStore: "main"}}
	create(t, p)
	eventually(t, "the project", func() string {
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil || p.Status.Phase != v1alpha1.PhaseReady {
			return fmt.Sprintf("it is %q", p.Status.Phase)
		}
		return ""
	})
	accepts := map[string]string{project.LabelAccepts: "true"}
	for name, labels := range map[string]map[string]string{"shop": accepts, "closing": accepts, "closed": nil, "kube-odd": accepts, "iso-sneaky": accepts} {
		create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}})
	}
	create(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "theirs"}})
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "notes"},
		Spec: v1alpha1.DatabaseSpec{Preset: "small", Storage: *amount("1Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
	create(t, db)

	credential := func(name string, change ...func(*v1alpha1.CredentialSpec)) *v1alpha1.Credential {
		o := &v1alpha1.Credential{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: name}, Spec: v1alpha1.CredentialSpec{Database: "notes", Access: v1alpha1.AccessReadWrite,
			Application: &v1alpha1.ApplicationTarget{Namespace: "shop", SecretName: name}}}
		for _, f := range change {
			f(&o.Spec)
		}
		return o
	}
	in := func(namespace, secret string) func(*v1alpha1.CredentialSpec) {
		return func(s *v1alpha1.CredentialSpec) {
			s.Application = &v1alpha1.ApplicationTarget{Namespace: namespace, SecretName: secret}
		}
	}
	person := func(until time.Time, verifier string) func(*v1alpha1.CredentialSpec) {
		return func(s *v1alpha1.CredentialSpec) {
			s.Application, s.Person = nil, &v1alpha1.PersonTarget{UserID: "ada", ExpiresAt: metav1.NewTime(until), Verifier: verifier}
		}
	}
	becomes := func(t *testing.T, o *v1alpha1.Credential, reason string) {
		t.Helper()
		eventually(t, o.Name+" to be "+reason, func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
				return err.Error()
			}
			ready := meta.FindStatusCondition(o.Status.Conditions, v1alpha1.ConditionReady)
			if ready == nil || ready.Reason != reason || o.Status.ObservedGeneration != o.Generation {
				return fmt.Sprintf("it is %+v", ready)
			}
			return ""
		})
	}
	secretOf := func(t *testing.T, o *v1alpha1.Credential) *corev1.Secret {
		t.Helper()
		var s corev1.Secret
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: o.Spec.Application.Namespace, Name: o.Spec.Application.SecretName}, &s); err != nil {
			t.Fatal(err)
		}
		return &s
	}
	works := func(t *testing.T, s *corev1.Secret) error {
		t.Helper()
		conn, err := server.As(t.Context(), string(s.Data["database"]), string(s.Data["user"]), string(s.Data["password"]))
		if err == nil {
			_ = conn.Close(t.Context())
		}
		return err
	}
	gone := func(t *testing.T, o client.Object) {
		t.Helper()
		eventually(t, o.GetName()+" to be gone", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(o), o); !apierrors.IsNotFound(err) {
				return fmt.Sprintf("it is still there: %v", err)
			}
			return ""
		})
	}

	t.Run("what is refused", func(t *testing.T) {
		for name, test := range map[string]struct {
			o    *v1alpha1.Credential
			want string
		}{
			"a namespace without the label": {credential("a", in("closed", "a")), `"closed" does not accept credentials; those that do are: closing, shop. A platform administrator can admit another`},
			"a namespace that is not there": {credential("a", in("nowhere", "a")), `"nowhere" does not accept credentials`},
			"a namespace of Kubernetes":     {credential("a", in("kube-odd", "a")), `"kube-odd" does not accept credentials`},
			"the namespace of a project":    {credential("a", in("iso-apps", "a")), `"iso-apps" does not accept credentials`},
			"one that looks like it":        {credential("a", in("iso-sneaky", "a")), `"iso-sneaky" does not accept credentials`},
			"a Secret of somebody else":     {credential("a", in("shop", "theirs")), `already has a Secret "theirs"; give another name`},
			"no database":                   {credential("a", func(s *v1alpha1.CredentialSpec) { s.Database = "none" }), `"none"`},
			"a long name":                   {credential(strings.Repeat("a", 59)), "at most 58 characters"},
			"a person for too long":         {credential("a", person(time.Now().Add(25*time.Hour), "x")), "within 24 hours from now"},
			"a person in the past":          {credential("a", person(time.Now().Add(-time.Hour), "x")), "within 24 hours from now"},
		} {
			if err := c.Create(t.Context(), test.o); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("%s: got %v, want %s", name, err, test.want)
			}
		}
	})

	admits(t, c, db, "isotope-system")
	early := credential("early")
	create(t, early)
	becomes(t, early, "WaitingForDatabase")
	create(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-apps", Name: "notes-ca"}, Data: map[string][]byte{"ca.crt": []byte("the authority")}})
	pretendRunning(t, c, "notes")
	becomes(t, early, "Ready")
	other := credential("other", func(s *v1alpha1.CredentialSpec) { s.Access = v1alpha1.AccessReadOnly })
	create(t, other)
	becomes(t, other, "Ready")

	t.Run("their namespaces get to the database, and no others", func(t *testing.T) {
		admits(t, c, db, "isotope-system", "shop")
		more := credential("more", in("closing", "more"))
		create(t, more)
		admits(t, c, db, "closing", "isotope-system", "shop")
		if err := c.Delete(t.Context(), more); err != nil {
			t.Fatal(err)
		}
		admits(t, c, db, "isotope-system", "shop")
		// Somebody who takes a policy away does not open the database.
		if err := c.Delete(t.Context(), &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: db.Namespace, Name: db.Name}}); err != nil {
			t.Fatal(err)
		}
		admits(t, c, db, "isotope-system", "shop")
	})

	t.Run("the Secret has all that is needed", func(t *testing.T) {
		s := secretOf(t, early)
		if err := works(t, s); err != nil {
			t.Error(err)
		}
		password := string(s.Data["password"])
		for key, want := range map[string]string{"host": "notes-pooled.iso-apps.svc", "port": "5432", "database": "notes", "user": "cred_early", "ca.crt": "the authority",
			"uri": "postgresql://cred_early:" + password + "@notes-pooled.iso-apps.svc:5432/notes?sslmode=require"} {
			if got := string(s.Data[key]); got != want {
				t.Errorf("%s is %q, want %q", key, strings.ReplaceAll(got, password, "…"), strings.ReplaceAll(want, password, "…"))
			}
		}
		if len(password) < 26 || s.Data["read-only-uri"] != nil {
			t.Errorf("a password of %d characters, and %d keys", len(password), len(s.Data))
		}
		var all v1alpha1.CredentialList
		if err := c.List(t.Context(), &all); err != nil || strings.Contains(fmt.Sprintf("%+v", all), password) {
			t.Errorf("the password is in a Credential, or: %v", err)
		}
	})

	t.Run("rotating changes the same Secret, and no other", func(t *testing.T) {
		before, untouched := secretOf(t, early), secretOf(t, other)
		change := early.DeepCopy()
		change.Spec.Rotation++
		if err := c.Patch(t.Context(), change, client.MergeFrom(early)); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the rotation", func() string {
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(early), early); err != nil || early.Status.ObservedRotation != 1 {
				return fmt.Sprintf("the last was %d: %v", early.Status.ObservedRotation, err)
			}
			return ""
		})
		after := secretOf(t, early)
		if after.UID != before.UID || string(after.Data["password"]) == string(before.Data["password"]) {
			t.Error("it is another Secret, or the same password")
		}
		if err := works(t, after); err != nil {
			t.Error(err)
		}
		if works(t, before) == nil {
			t.Error("the old password still works")
		}
		if err := works(t, untouched); err != nil || secretOf(t, other).ResourceVersion != untouched.ResourceVersion {
			t.Errorf("the other credential changed: %v", err)
		}
	})

	t.Run("a Secret that was deleted comes back, with a password that works", func(t *testing.T) {
		if err := c.Delete(t.Context(), secretOf(t, other)); err != nil {
			t.Fatal(err)
		}
		// A change to the database has it looked at, which would happen in ten minutes anyway.
		now := db.DeepCopy()
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(db), now); err != nil {
			t.Fatal(err)
		}
		before := now.DeepCopy()
		now.Labels = map[string]string{"looked": "at"}
		if err := c.Patch(t.Context(), now, client.MergeFrom(before)); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the Secret", func() string {
			var s corev1.Secret
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: "shop", Name: "other"}, &s); err != nil {
				return err.Error()
			}
			if err := works(t, &s); err != nil {
				return err.Error()
			}
			return ""
		})
	})

	t.Run("a person's ends at its time", func(t *testing.T) {
		verifier, err := postgres.New().Verifier("shown once")
		if err != nil {
			t.Fatal(err)
		}
		short := credential("person", person(time.Now().Add(6*time.Second), verifier))
		create(t, short)
		becomes(t, short, "Ready")
		login := &corev1.Secret{Data: map[string][]byte{"database": []byte("notes"), "user": []byte("cred_person"), "password": []byte("shown once")}}
		if err := works(t, login); err != nil {
			t.Error(err)
		}
		conn, err := server.As(t.Context(), "notes", "cred_person", "shown once")
		if err != nil {
			t.Fatal(err)
		}
		rotated := short.DeepCopy()
		rotated.Spec.Rotation++
		if err := c.Patch(t.Context(), rotated, client.MergeFrom(short)); err == nil || !strings.Contains(err.Error(), "issue another instead") {
			t.Errorf("rotating it: %v", err)
		}
		gone(t, short)
		if works(t, login) == nil || conn.Ping(t.Context()) == nil {
			t.Error("the password or a session still works")
		}
	})

	t.Run("revoking one leaves the others", func(t *testing.T) {
		secret := secretOf(t, early)
		conn, err := server.As(t.Context(), "notes", "cred_early", string(secret.Data["password"]))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(t.Context(), early); err != nil {
			t.Fatal(err)
		}
		gone(t, early)
		gone(t, secret.DeepCopy())
		if works(t, secret) == nil || conn.Ping(t.Context()) == nil {
			t.Error("the password or a session still works")
		}
		if err := works(t, secretOf(t, other)); err != nil {
			t.Errorf("the other: %v", err)
		}
	})

	t.Run("a Secret that somebody else made in the meantime stays", func(t *testing.T) {
		create(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "early"}, Data: map[string][]byte{"mine": []byte("yes")}})
		if err := c.Create(t.Context(), credential("early")); err == nil {
			t.Error("it was accepted")
		}
		// One that lost its marks is no longer Isotope's to change or delete.
		s := secretOf(t, other)
		s.Annotations = nil
		if err := c.Update(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(t.Context(), other); err != nil {
			t.Fatal(err)
		}
		gone(t, other)
		secretOf(t, other)
	})

	t.Run("a namespace that stops accepting them gets no new password", func(t *testing.T) {
		o := credential("late", in("closing", "late"))
		create(t, o)
		becomes(t, o, "Ready")
		if err := c.Patch(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "closing"}}, client.RawPatch("application/merge-patch+json", []byte(`{"metadata":{"labels":{"`+project.LabelAccepts+`":null}}}`))); err != nil {
			t.Fatal(err)
		}
		before, change := secretOf(t, o), o.DeepCopy()
		change.Spec.Rotation++
		if err := c.Patch(t.Context(), change, client.MergeFrom(o)); err != nil {
			t.Fatal(err)
		}
		becomes(t, o, "NamespaceNotAdmitted")
		if secretOf(t, o).ResourceVersion != before.ResourceVersion {
			t.Error("the Secret changed")
		}
	})
}
