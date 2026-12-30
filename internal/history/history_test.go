package history_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/pgtest"
)

func TestReplicasMigrateTogetherAndAgain(t *testing.T) {
	connection := pgtest.Start(t)
	var replicas sync.WaitGroup
	for range 4 {
		replicas.Go(func() {
			store, err := history.Open(t.Context(), connection)
			if err != nil {
				t.Error(err)
				return
			}
			store.Close()
		})
	}
	replicas.Wait()
}

func TestAConnectionStringIsNotQuoted(t *testing.T) {
	_, err := history.Open(t.Context(), "postgres://user:hunter2@host:notaport/db")
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
}
