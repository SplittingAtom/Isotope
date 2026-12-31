package pgtest

import (
	"errors"
	"net"
	"testing"
	"time"
)

func TestAPortThatIsTaken(t *testing.T) {
	other, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	began := time.Now()
	if _, err := startAt(t, other.Addr().String(), "POSTGRES_HOST_AUTH_METHOD=trust", ""); !errors.Is(err, errTaken) {
		t.Errorf("after %s: %v", time.Since(began), err)
	}
}
