package v1alpha1_test

import (
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/kubetest"
)

func one[T any](v T) *T { return &v }

var now = metav1.NewTime(time.Date(2027, 4, 1, 12, 0, 0, 0, time.UTC))

func named(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: "default"}
}

func database(name string) *v1alpha1.Database {
	return &v1alpha1.Database{ObjectMeta: named(name), Spec: v1alpha1.DatabaseSpec{
		Preset: "small", Storage: resource.MustParse("10Gi"), Postgres: &v1alpha1.PostgresSpec{Version: "18"}}}
}

// status is what every kind carries.
func status() v1alpha1.Status {
	return v1alpha1.Status{Phase: v1alpha1.PhaseReady, ObservedGeneration: 1,
		Conditions: []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Ready", LastTransitionTime: now}},
		LastOperation: &v1alpha1.LastOperation{Name: "op-1", Type: v1alpha1.OperationCreate,
			Phase: v1alpha1.OperationSucceeded, StartedAt: &now, FinishedAt: &now}}
}

// everyKind returns one object of each kind, and a function that sets its status.
func everyKind() map[client.Object]func(client.Object) {
	return map[client.Object]func(client.Object){
		&v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "team-apps"}, Spec: v1alpha1.ProjectSpec{
			Groups: v1alpha1.GroupBindings{Owners: []string{"Isotope Owners"}}, ObjectStore: "main",
			Quota: v1alpha1.Quota{CPU: resource.NewQuantity(4, resource.DecimalSI), Databases: one(int32(5))}}}: func(o client.Object) { o.(*v1alpha1.Project).Status.Status = status() },
		database("round-trip"): func(o client.Object) { o.(*v1alpha1.Database).Status.Status = status() },
		&v1alpha1.Credential{ObjectMeta: named("web"), Spec: v1alpha1.CredentialSpec{Database: "notes", Access: v1alpha1.AccessReadWrite,
			Application: &v1alpha1.ApplicationTarget{Namespace: "shop", SecretName: "notes-database"}}}: func(o client.Object) { o.(*v1alpha1.Credential).Status.Status = status() },
		&v1alpha1.Backup{ObjectMeta: named("before-launch"), Spec: v1alpha1.BackupSpec{Database: "notes"}}: func(o client.Object) { o.(*v1alpha1.Backup).Status.Status = status() },
		&v1alpha1.Restore{ObjectMeta: named("again"), Spec: v1alpha1.RestoreSpec{
			Source: v1alpha1.RestoreSource{Database: "notes", PointInTime: &now},
			Target: v1alpha1.RestoreTarget{Name: "notes-again"}}}: func(o client.Object) { o.(*v1alpha1.Restore).Status.Status = status() },
		&v1alpha1.Operation{ObjectMeta: named("op-1"), Spec: v1alpha1.OperationSpec{Database: "notes", Type: v1alpha1.OperationCreate,
			Requester: v1alpha1.Requester{Kind: "person", ID: "1", Name: "Ada", Agent: "helper"}}}: func(o client.Object) {
			s, op := status(), o.(*v1alpha1.Operation)
			op.Status = v1alpha1.OperationStatus{Phase: v1alpha1.OperationSucceeded, Conditions: s.Conditions, LastOperation: s.LastOperation,
				Steps: []v1alpha1.OperationStep{{Name: "start", Phase: v1alpha1.OperationSucceeded}}}
		},
		&v1alpha1.PostgresCatalog{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PostgresCatalogSpec{
			Versions: []v1alpha1.PostgresVersion{{Major: "18", Version: "18.4", Image: "example.com/postgresql:18.4",
				Extensions: []v1alpha1.CatalogExtension{{Name: "vector", Image: "example.com/pgvector:0.8.7-18"}, {Name: "pg_trgm"}}}}}}: func(o client.Object) { o.(*v1alpha1.PostgresCatalog).Status.Status = status() },
		&v1alpha1.ComputePreset{ObjectMeta: metav1.ObjectMeta{Name: "small"}, Spec: v1alpha1.ComputePresetSpec{
			CPU: resource.MustParse("500m"), Memory: resource.MustParse("1Gi"), Postgres: v1alpha1.PostgresPreset{
				SharedBuffers: resource.MustParse("256Mi"), EffectiveCacheSize: resource.MustParse("768Mi"), WorkMem: resource.MustParse("4Mi"),
				MaintenanceWorkMem: resource.MustParse("64Mi"), MaxConnections: 100}}}: func(o client.Object) { o.(*v1alpha1.ComputePreset).Status.Status = status() },
		&v1alpha1.ObjectStore{ObjectMeta: metav1.ObjectMeta{Name: "main"}, Spec: v1alpha1.ObjectStoreSpec{
			EndpointURL: "https://s3.example.com", Bucket: "backups", CredentialsSecret: "store-main"}}: func(o client.Object) { o.(*v1alpha1.ObjectStore).Status.Status = status() },
		&v1alpha1.ParameterPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.ParameterPolicySpec{
			Parameters: []v1alpha1.ParameterRule{{Name: "statement_timeout", Type: "duration", Min: "0", Max: "1h"},
				{Name: "wal_level", Type: "enum", Values: []string{"replica", "logical"}, RestartRequired: true}}}}: func(o client.Object) { o.(*v1alpha1.ParameterPolicy).Status.Status = status() },
		&v1alpha1.PlatformSettings{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSettingsSpec{
			DefaultQuota: v1alpha1.Quota{Databases: one(int32(5))}, MaxRetentionDays: one(int32(14))}}: func(o client.Object) { o.(*v1alpha1.PlatformSettings).Status.Status = status() },
	}
}

// TestResources shares one API server between its parts, which do not touch each other's objects.
func TestResources(t *testing.T) {
	c := kubetest.Start(t)

	t.Run("every kind round-trips with its status", func(t *testing.T) {
		kinds := map[string]bool{}
		for object, setStatus := range everyKind() {
			gvk, err := c.GroupVersionKindFor(object)
			if err != nil {
				t.Fatal(err)
			}
			kinds[gvk.Kind] = true
			t.Run(gvk.Kind, func(t *testing.T) {
				if err := c.Create(t.Context(), object); err != nil {
					t.Fatal(err)
				}
				setStatus(object)
				if err := c.Status().Update(t.Context(), object); err != nil {
					t.Fatal(err)
				}
				got := object.DeepCopyObject().(client.Object)
				if err := c.Get(t.Context(), client.ObjectKeyFromObject(object), got); err != nil {
					t.Fatal(err)
				}
				if !equality.Semantic.DeepEqual(object, got) {
					t.Errorf("stored %+v\nread %+v", object, got)
				}

				// The same three fields, read the way kubectl reads them.
				raw := &unstructured.Unstructured{}
				raw.SetGroupVersionKind(gvk)
				if err := c.Get(t.Context(), client.ObjectKeyFromObject(object), raw); err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{"phase", "conditions", "lastOperation"} {
					if _, found, _ := unstructured.NestedFieldNoCopy(raw.Object, "status", path); !found {
						t.Errorf("status has no %s", path)
					}
				}
			})
		}
		if len(kinds) != 11 {
			t.Errorf("%d kinds were tested, want the 10 of the spec and PlatformSettings: %v", len(kinds), kinds)
		}
	})

	t.Run("defaults", func(t *testing.T) {
		db := database("defaults")
		if err := c.Create(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		s := db.Spec
		if s.Engine != v1alpha1.EnginePostgres || s.Flavor != v1alpha1.FlavorStandard || s.Shape != v1alpha1.ShapeSingle ||
			s.State != v1alpha1.StateRunning || s.Backup.RetentionDays != 7 || s.DeletionProtection != nil || s.Exposure.External {
			t.Errorf("defaults are %+v", s)
		}
		project := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "defaults"}}
		if err := c.Create(t.Context(), project); err != nil {
			t.Fatal(err)
		}
		if w := project.Spec.MaintenanceWindow; w == nil || w.Day != "sunday" || w.StartUTC != "02:00" {
			t.Errorf("maintenance window %+v", w)
		}
	})

	t.Run("the example in the spec is accepted", func(t *testing.T) {
		if err := c.Create(t.Context(), parse(t, "Database", "example", `
engine: postgres
flavor: vector
preset: small
storage: 10Gi
shape: single
readReplicas: 0
state: running
deletionProtection: false
backup: {retentionDays: 7}
maintenanceWindow: {day: sunday, startUTC: "02:00"}
exposure: {external: false}
postgres:
  version: "18"
  extensions: [vector]
  parameters: {statement_timeout: "30s"}`)); err != nil {
			t.Error(err)
		}
	})

	t.Run("what is wrong is refused and explained", func(t *testing.T) {
		const db = "preset: small\nstorage: 1Gi\npostgres: {version: \"18\"}\n"
		const cred = "database: notes\naccess: owner\n"
		for _, test := range []struct{ name, kind, spec, want string }{
			{"another engine", "Database", "engine: mysql\n" + db, `supported values: "postgres"`},
			{"no postgres section", "Database", "preset: small\nstorage: 1Gi", "needs a postgres section"},
			{"unknown shape", "Database", "shape: huge\n" + db, `"single", "highly-available"`},
			{"external without addresses", "Database", "exposure: {external: true}\n" + db, "at least one entry in allowedAddresses"},
			{"external with an empty list", "Database", "exposure: {external: true, allowedAddresses: []}\n" + db, "at least one entry in allowedAddresses"},
			{"not an address range", "Database", "exposure: {external: true, allowedAddresses: [everywhere]}\n" + db, "such as 203.0.113.7/32"},
			{"no retention", "Database", "backup: {retentionDays: 0}\n" + db, "greater than or equal to 1"},
			{"bad window", "Database", "maintenanceWindow: {day: sunday, startUTC: \"26:00\"}\n" + db, "startUTC"},
			{"no consumer", "Credential", cred, "exactly one consumer"},
			{"two consumers", "Credential", cred + "application: {namespace: a, secretName: b}\nperson: {userID: x, expiresAt: \"2027-01-01T00:00:00Z\", verifier: x}", "exactly one consumer"},
			{"unknown access", "Credential", "database: notes\naccess: everything\napplication: {namespace: a, secretName: b}", `"read-only", "read-write", "owner"`},
			{"superuser for an application", "Credential", "database: notes\naccess: superuser\napplication: {namespace: a, secretName: b}", "only a person can be a superuser"},
			{"backup and time", "Restore", "source: {database: notes, backup: a, pointInTime: \"2027-01-01T00:00:00Z\"}\ntarget: {name: b}", "not both"},
			{"password in the address", "ObjectStore", "endpointURL: https://user:hunter2@s3.example.com\nbucket: backups\ncredentialsSecret: s", "give the keys separately"},
			{"minor of another major", "PostgresCatalog", "versions: [{major: \"18\", version: \"19.1\", image: a}]", "must be a minor version of major"},
			{"unsupported major", "PostgresCatalog", "versions: [{major: \"17\", version: \"17.1\", image: a}]", `"18", "19"`},
			{"enum without values", "ParameterPolicy", "parameters: [{name: a, type: enum}]", "values are needed"},
		} {
			t.Run(test.name, func(t *testing.T) {
				err := c.Create(t.Context(), parse(t, test.kind, "refused", test.spec))
				if err == nil || !strings.Contains(err.Error(), test.want) {
					t.Errorf("got %v\nwant it to say %q", err, test.want)
				}
			})
		}
		long := database(strings.Repeat("a", 41))
		if err := c.Create(t.Context(), long); err == nil || !strings.Contains(err.Error(), "at most 40") {
			t.Errorf("a name of 41 letters: %v", err)
		}
	})

	t.Run("what may not change", func(t *testing.T) {
		db := database("fixed")
		cred := &v1alpha1.Credential{ObjectMeta: named("fixed"), Spec: v1alpha1.CredentialSpec{Database: "notes", Access: v1alpha1.AccessReadOnly,
			Rotation: 2, Application: &v1alpha1.ApplicationTarget{Namespace: "shop", SecretName: "a"}}}
		backup := &v1alpha1.Backup{ObjectMeta: named("fixed"), Spec: v1alpha1.BackupSpec{Database: "notes"}}
		for _, object := range []client.Object{db, cred, backup} {
			if err := c.Create(t.Context(), object); err != nil {
				t.Fatal(err)
			}
		}
		for name, test := range map[string]struct {
			object client.Object
			change func(client.Object)
			want   string
		}{
			"flavor":        {db, func(o client.Object) { o.(*v1alpha1.Database).Spec.Flavor = "vector" }, "enable the vector extension instead"},
			"access":        {cred, func(o client.Object) { o.(*v1alpha1.Credential).Spec.Access = v1alpha1.AccessOwner }, "issue another"},
			"target":        {cred, func(o client.Object) { o.(*v1alpha1.Credential).Spec.Application.Namespace = "bank" }, "issue another"},
			"rotation back": {cred, func(o client.Object) { o.(*v1alpha1.Credential).Spec.Rotation = 1 }, "only goes up"},
			"backup source": {backup, func(o client.Object) { o.(*v1alpha1.Backup).Spec.Database = "b" }, "take another"},
		} {
			t.Run(name, func(t *testing.T) {
				changed := test.object.DeepCopyObject().(client.Object)
				test.change(changed)
				if err := c.Update(t.Context(), changed); err == nil || !strings.Contains(err.Error(), test.want) {
					t.Errorf("got %v\nwant it to say %q", err, test.want)
				}
			})
		}
		cred.Spec.Rotation = 3
		if err := c.Update(t.Context(), cred); err != nil {
			t.Errorf("rotating: %v", err)
		}
		db.Spec.Shape = v1alpha1.ShapeHighlyAvailable
		if err := c.Update(t.Context(), db); err != nil {
			t.Errorf("changing the shape: %v", err)
		}
	})

	t.Run("an operation takes a phase added later", func(t *testing.T) {
		op := &v1alpha1.Operation{ObjectMeta: named("held"), Spec: v1alpha1.OperationSpec{Database: "notes", Type: v1alpha1.OperationDelete,
			Requester: v1alpha1.Requester{Kind: "person", Name: "Ada"}}}
		if err := c.Create(t.Context(), op); err != nil {
			t.Fatal(err)
		}
		op.Status.Phase = "Held"
		if err := c.Status().Update(t.Context(), op); err != nil {
			t.Error(err)
		}
	})
}

func parse(t *testing.T, kind, name, spec string) *unstructured.Unstructured {
	t.Helper()
	object := &unstructured.Unstructured{Object: map[string]any{}}
	object.SetGroupVersionKind(v1alpha1.GroupVersion.WithKind(kind))
	object.SetName(name)
	switch kind {
	case "Database", "Credential", "Restore":
		object.SetNamespace("default")
	}
	var fields map[string]any
	if err := yaml.Unmarshal([]byte(spec), &fields); err != nil {
		t.Fatal(err)
	}
	object.Object["spec"] = fields
	return object
}
