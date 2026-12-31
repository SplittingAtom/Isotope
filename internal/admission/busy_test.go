package admission

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/operation"
)

// The record of an operation is finished a moment before the database says so.
func TestWhoeverWaitedForAnOperationMayGoOn(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	now := metav1.Now()
	db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-shop", Name: "orders", UID: "12345678-0000", Generation: 2}}
	db.Status.LastOperation = &v1alpha1.LastOperation{Name: operation.Change(db, 2), Type: v1alpha1.OperationUpdate, Phase: v1alpha1.OperationRunning, StartedAt: &now}
	record := func(phase v1alpha1.OperationPhase) client.Object {
		o := &v1alpha1.Operation{ObjectMeta: metav1.ObjectMeta{Namespace: "iso-shop", Name: db.Status.LastOperation.Name}}
		o.Status.Phase = phase
		return o
	}
	for name, test := range map[string]struct {
		records []client.Object
		change  func(*v1alpha1.Database)
		want    string
	}{
		"it runs":                  {records: []client.Object{record(v1alpha1.OperationRunning)}, want: "still running"},
		"it has succeeded":         {records: []client.Object{record(v1alpha1.OperationSucceeded)}},
		"it is in the history":     {},
		"another change came next": {records: []client.Object{record(v1alpha1.OperationSucceeded)}, change: func(db *v1alpha1.Database) { db.Generation = 3 }, want: "changed a moment ago"},
	} {
		db := db.DeepCopy()
		if test.change != nil {
			test.change(db)
		}
		err := (&Check{Reader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(test.records...).Build()}).free(t.Context(), db)
		if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
