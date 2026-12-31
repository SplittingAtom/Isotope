package process

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVersionCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(t.Context(), "isotope-api", []string{"version"}, &out, &errOut, Binary{}); code != 0 {
		t.Fatalf("exit code %d, stderr %q", code, errOut.String())
	}
	if got, want := out.String(), "isotope-api dev (commit unknown)\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCheckSaysWhatIsMissing(t *testing.T) {
	for want, missing := range map[string][]string{"everything is there\n": nil, "- one\n- two\n": {"one", "two"}} {
		var out, errOut bytes.Buffer
		read := ""
		code := run(t.Context(), "isotope-api", []string{"check", "--of", "this"}, &out, &errOut, Binary{
			Flags: func(f *flag.FlagSet) { f.StringVar(&read, "of", "", "") },
			Check: func(context.Context) []string { return missing },
		})
		if out.String() != want || (code == 0) != (missing == nil) || read != "this" {
			t.Errorf("exit code %d, flag %q, output %q, want %q", code, read, out.String(), want)
		}
	}
}

func TestBadArgumentsAreRefused(t *testing.T) {
	for _, args := range [][]string{{"serve"}, {"--no-such-flag"}} {
		var out, errOut bytes.Buffer
		if code := run(t.Context(), "isotope-api", args, &out, &errOut, Binary{}); code != 2 {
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
	if code := run(t.Context(), "isotope-api", []string{"--listen", taken.Addr().String()}, &out, &errOut, Binary{}); code != 1 {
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
	if code := run(ctx, "isotope-api", []string{"--listen", "127.0.0.1:0"}, io.Discard, errOut, Binary{}); code != 0 {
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
	mux := http.NewServeMux()
	addHealth(mux, nil)
	mux.HandleFunc("GET /slow", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "finished")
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

func TestABinaryAddsFlagsAndWork(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var who string
	stopped := false
	binary := Binary{
		Flags: func(flags *flag.FlagSet) { flags.StringVar(&who, "who", "", "") },
		Setup: func(context.Context, *slog.Logger, *http.ServeMux) (Work, error) {
			return Work{Run: func(ctx context.Context) error {
				cancel()
				<-ctx.Done()
				stopped = true
				return nil
			}}, nil
		},
	}
	if code := run(ctx, "isotope-api", []string{"--listen", "127.0.0.1:0", "--who", "ada"}, io.Discard, io.Discard, binary); code != 0 {
		t.Errorf("exit code %d", code)
	}
	if who != "ada" || !stopped {
		t.Errorf("who %q, stopped %v", who, stopped)
	}
}

func TestTheProcessStopsWhenItsWorkCannotGoOn(t *testing.T) {
	broken := errors.New("broken")
	for name, setup := range map[string]func(context.Context, *slog.Logger, *http.ServeMux) (Work, error){
		"setup fails": func(context.Context, *slog.Logger, *http.ServeMux) (Work, error) { return Work{}, broken },
		"work fails": func(context.Context, *slog.Logger, *http.ServeMux) (Work, error) {
			return Work{Run: func(context.Context) error { return broken }}, nil
		},
		"work is over": func(context.Context, *slog.Logger, *http.ServeMux) (Work, error) {
			return Work{Run: func(context.Context) error { return nil }}, nil
		},
	} {
		var log bytes.Buffer
		if code := run(t.Context(), "isotope-api", []string{"--listen", "127.0.0.1:0"}, io.Discard, &log, Binary{Setup: setup}); code != 1 {
			t.Errorf("%s: exit code %d, log %s", name, code, log.String())
		}
	}
}

func TestReadiness(t *testing.T) {
	ready := false
	mux := http.NewServeMux()
	addHealth(mux, func() bool { return ready })
	for _, want := range []int{http.StatusServiceUnavailable, http.StatusOK} {
		answer := httptest.NewRecorder()
		mux.ServeHTTP(answer, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if answer.Code != want {
			t.Errorf("ready %v: %d, want %d", ready, answer.Code, want)
		}
		ready = true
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
