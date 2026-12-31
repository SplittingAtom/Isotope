package maintenance

import (
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

func TestNext(t *testing.T) {
	at := func(text string) time.Time {
		got, err := time.Parse("2006-01-02 15:04", text)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, uid := range []types.UID{"a", "b", "c", "d"} {
		db := &v1alpha1.Database{ObjectMeta: metav1.ObjectMeta{UID: uid}}
		for _, test := range []struct{ day, start, from, begins string }{ // 2027-01-03 is a Sunday.
			{"sunday", "02:00", "2027-01-01 12:00", "2027-01-03 02:00"},
			{"sunday", "02:00", "2027-01-03 01:59", "2027-01-03 02:00"},
			{"sunday", "02:00", "2027-01-03 02:45", ""},
			{"sunday", "02:00", "2027-01-03 03:00", "2027-01-10 02:00"},
			{"saturday", "23:30", "2027-01-03 00:15", ""},
			{"saturday", "23:30", "2027-01-03 00:30", "2027-01-09 23:30"},
			{"monday", "00:00", "2027-01-03 23:59", "2027-01-04 00:00"},
		} {
			from := at(test.from)
			got := Next(v1alpha1.MaintenanceWindow{Day: test.day, StartUTC: test.start}, db, from)
			if test.begins == "" {
				if !got.Equal(from) {
					t.Errorf("%+v: got %s, want at once", test, got)
				}
			} else if begins := at(test.begins); got.Before(begins) || !got.Before(begins.Add(spread*time.Minute)) {
				t.Errorf("%+v: got %s", test, got)
			}
		}
	}
}

func TestWindow(t *testing.T) {
	own, projects := &v1alpha1.MaintenanceWindow{Day: "monday", StartUTC: "01:00"}, &v1alpha1.MaintenanceWindow{Day: "friday", StartUTC: "05:00"}
	db, p := &v1alpha1.Database{}, &v1alpha1.Project{}
	if got := Window(db, p); got != fallback {
		t.Errorf("without any: %+v", got)
	}
	if p.Spec.MaintenanceWindow = projects; Window(db, p) != *projects {
		t.Error("the project's does not apply")
	}
	if db.Spec.MaintenanceWindow = own; Window(db, p) != *own {
		t.Error("its own does not come first")
	}
}
