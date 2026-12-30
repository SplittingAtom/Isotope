package postgres

import (
	"testing"
	"time"
)

func TestAFailedFirstBackupIsTakenAgain(t *testing.T) {
	for failed, want := range map[int]time.Duration{0: 0, 1: 30 * time.Second, 2: time.Minute, 7: 32 * time.Minute, 8: time.Hour, 500: time.Hour} {
		if got := patience(failed); got != want {
			t.Errorf("after %d failures: %s, want %s", failed, got, want)
		}
	}
}
