package history_test

import (
	"net"
	"strings"
	"sync"
	"testing"
	"time"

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

func TestAnAttemptThatGetsNoAnswerEnds(t *testing.T) {
	silent, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	store, err := history.New(t.Context(), "postgres://isotope@"+silent.Addr().String()+"/isotope?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	began := time.Now()
	if err := store.Migrate(t.Context()); err == nil || time.Since(began) > 20*time.Second {
		t.Errorf("after %s: %v", time.Since(began), err)
	}
}
