package process

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestVersionCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(t.Context(), "isotope-api", []string{"version"}, &out, &errOut, nil); code != 0 {
		t.Fatalf("exit code %d, stderr %q", code, errOut.String())
	}
	if got, want := out.String(), "isotope-api dev (commit unknown)\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestBadArgumentsAreRefused(t *testing.T) {
	for _, args := range [][]string{{"serve"}, {"--no-such-flag"}} {
		var out, errOut bytes.Buffer
		if code := run(t.Context(), "isotope-api", args, &out, &errOut, nil); code != 2 {
			t.Errorf("%v: exit code %d, want 2", args, code)
		}
		if errOut.Len() == 0 {
			t.Errorf("%v: nothing said about what was wrong", args)
		}
	}
}

func TestListenFailureIsAnError(t *testing.T) {
	taken, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()

	var out, errOut bytes.Buffer
	if code := run(t.Context(), "isotope-api", []string{"--listen", taken.Addr().String()}, &out, &errOut, nil); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
}

// stopWhenStarted ends the context once the log says the server has started.
type stopWhenStarted struct {
	bytes.Buffer
	stop context.CancelFunc
}

func (w *stopWhenStarted) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"msg":"started"`)) {
		w.stop()
	}
	return w.Buffer.Write(p)
}

func TestRunStopsCleanlyAndLogsJSON(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errOut := &stopWhenStarted{stop: cancel}
	if code := run(ctx, "isotope-api", []string{"--listen", "127.0.0.1:0"}, io.Discard, errOut, nil); code != 0 {
		t.Fatalf("exit code %d, log %s", code, errOut.String())
	}
	lines := 0
	for line := range strings.Lines(errOut.String()) {
		lines++
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		if entry["component"] != "isotope-api" {
			t.Errorf("log line does not name its component: %q", line)
		}
	}
	if lines != 2 {
		t.Errorf("%d log lines, want started and stopped", lines)
	}
}

func TestServeAnswersThenFinishesRequestsInFlight(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	mux := newMux(func(mux *http.ServeMux) {
		mux.HandleFunc("GET /slow", func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			_, _ = io.WriteString(w, "finished")
		})
	})
	served := make(chan error, 1)
	go func() { served <- serve(ctx, listener, mux) }()
	base := "http://" + listener.Addr().String()

	for _, path := range []string{"/healthz", "/readyz"} {
		if status, body := get(t, base+path); status != http.StatusOK || body != "ok\n" {
			t.Errorf("%s: %d %q", path, status, body)
		}
	}

	slow := make(chan string, 1)
	go func() {
		_, body := get(t, base+"/slow")
		slow <- body
	}()
	<-started
	cancel()
	close(release)
	if body := <-slow; body != "finished" {
		t.Errorf("a request in flight got %q", body)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("shutdown: %v", err)
		}
	case <-time.After(shutdownTimeout):
		t.Error("the server did not stop")
	}
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Error(err)
	}
	return response.StatusCode, string(body)
}
