package history_test

import (
	"testing"
	"time"

	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/pgtest"
)

func TestUsage(t *testing.T) {
	store, err := history.Open(t.Context(), pgtest.Start(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	// The last moment of January in UTC is February already further east.
	east := time.FixedZone("east", 5*3600)
	for _, at := range []struct {
		when time.Time
		use  history.Usage
	}{
		{time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC), history.Usage{Databases: 3, CPUMillis: 500, MemoryBytes: 9, StorageBytes: 40}},
		{time.Date(2027, 2, 1, 4, 59, 0, 0, east), history.Usage{Databases: 2, CPUMillis: 4000, MemoryBytes: 8, StorageBytes: 50}},
		{time.Date(2027, 2, 1, 5, 0, 0, 0, east), history.Usage{Databases: 1}},
	} {
		if err := store.SaveUsage(t.Context(), at.when, at.use); err != nil {
			t.Fatal(err)
		}
	}
	peaks, err := store.Peaks(t.Context())
	if err != nil || len(peaks) != 2 {
		t.Fatalf("got %+v, %v", peaks, err)
	}
	if want := (history.Usage{Databases: 3, CPUMillis: 4000, MemoryBytes: 9, StorageBytes: 50}); peaks[1].Usage != want || peaks[1].Month.Format(time.DateOnly) != "2027-01-01" {
		t.Errorf("got %+v, want %+v", peaks[1], want)
	}
	if peaks[0].Databases != 1 || peaks[0].Month.Format(time.DateOnly) != "2027-02-01" {
		t.Errorf("got %+v", peaks[0])
	}

	present := history.Usage{Databases: 2}
	if got := history.WithNow(peaks, time.Date(2027, 2, 9, 0, 0, 0, 0, time.UTC), present); len(got) != 2 || got[0].Databases != 2 || peaks[0].Databases != 1 {
		t.Errorf("in the same month: got %+v from %+v", got, peaks)
	}
	if got := history.WithNow(peaks, time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC), present); len(got) != 3 || got[0].Databases != 2 {
		t.Errorf("in a new month: got %+v", got)
	}

	now := time.Now().UTC().Truncate(time.Second)
	for _, b := range []history.BackupStorage{{Project: "a", Bytes: 5, MeasuredAt: now}, {Project: "b", Bytes: 6, MeasuredAt: now}, {Project: "a", Bytes: 4, MeasuredAt: now}} {
		if err := store.SaveBackupStorage(t.Context(), b); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.KeepBackupStorage(t.Context(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if got, err := store.BackupStorage(t.Context()); err != nil || len(got) != 1 || got[0].Bytes != 4 || !got[0].MeasuredAt.Equal(now) {
		t.Errorf("got %+v, %v", got, err)
	}
}
