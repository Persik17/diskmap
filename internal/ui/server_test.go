package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Persik17/diskmap/internal/app"
	"github.com/Persik17/diskmap/internal/report"
)

func do(t *testing.T, s *Server, method, target string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, target, nil)
	req.Host = "127.0.0.1:8099"
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()

	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return m
}

// waitFor polls the status endpoint until it leaves the running state.
func waitFor(t *testing.T, s *Server, want string) map[string]any {
	t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got := decode(t, do(t, s, http.MethodGet, "/api/status"))
		if got["state"] == want {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("status never reached %q", want)
	return nil
}

func TestServesTheEmbeddedPage(t *testing.T) {
	t.Parallel()

	rec := do(t, NewServer("test"), http.MethodGet, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	for _, want := range []string{"<title>diskmap</title>", "app.css", "app.js"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("page is missing %q", want)
		}
	}
}

func TestMetaOffersSomewhereToStart(t *testing.T) {
	t.Parallel()

	got := decode(t, do(t, NewServer("9.9.9"), http.MethodGet, "/api/meta"))

	if got["version"] != "9.9.9" {
		t.Errorf("version = %v", got["version"])
	}
	// Without these the window opens with an empty field and the user has
	// to know what to type.
	if list, _ := got["suggestions"].([]any); len(list) == 0 {
		t.Error("no suggestions offered")
	}
}

func TestStatusIsIdleBeforeAnyScan(t *testing.T) {
	t.Parallel()

	if got := decode(t, do(t, NewServer("test"), http.MethodGet, "/api/status")); got["state"] != "idle" {
		t.Errorf("state = %v, want idle", got["state"])
	}
}

func TestScanWithoutAPathMeansTheWholeMachine(t *testing.T) {
	t.Parallel()

	var got app.Request
	s := NewServer("test")
	s.scanner = func(_ context.Context, req app.Request) (app.Result, error) {
		got = req
		return app.Result{}, nil
	}

	// Opening the window asks this question, so it cannot be an error.
	if rec := do(t, s, http.MethodPost, "/api/scan"); rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	waitFor(t, s, "done")

	if len(got.Roots) != 0 {
		t.Errorf("Roots = %v, want empty so every drive is scanned", got.Roots)
	}
}

func TestScanWithAPathNarrowsToIt(t *testing.T) {
	t.Parallel()

	var got app.Request
	s := NewServer("test")
	s.scanner = func(_ context.Context, req app.Request) (app.Result, error) {
		got = req
		return app.Result{}, nil
	}

	do(t, s, http.MethodPost, "/api/scan?path=C:/Users/me/Downloads")
	waitFor(t, s, "done")

	if len(got.Roots) != 1 || got.Roots[0] != "C:/Users/me/Downloads" {
		t.Errorf("Roots = %v", got.Roots)
	}
}

func TestScanRejectsGet(t *testing.T) {
	t.Parallel()

	rec := do(t, NewServer("test"), http.MethodGet, "/api/scan?path=/tmp")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
}

func TestScanRunsAndReportsDone(t *testing.T) {
	t.Parallel()

	s := NewServer("test")
	s.scanner = func(context.Context, app.Request) (app.Result, error) {
		return app.Result{Report: report.Report{Root: `C:\x`, Total: 4242}}, nil
	}

	if rec := do(t, s, http.MethodPost, "/api/scan?path=C:/x"); rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}

	got := waitFor(t, s, "done")
	rep, _ := got["report"].(map[string]any)
	if rep == nil || rep["total"] != float64(4242) {
		t.Errorf("report = %v", got["report"])
	}
}

func TestScanSurfacesAFailure(t *testing.T) {
	t.Parallel()

	s := NewServer("test")
	s.scanner = func(context.Context, app.Request) (app.Result, error) {
		return app.Result{}, errors.New("access is denied")
	}

	do(t, s, http.MethodPost, "/api/scan?path=C:/x")

	got := waitFor(t, s, "error")
	// The page prints this directly, so it has to be something a person
	// can act on rather than a status code.
	if !strings.Contains(got["error"].(string), "access is denied") {
		t.Errorf("error = %v", got["error"])
	}
}

func TestASecondScanSupersedesTheFirst(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	s := NewServer("test")
	s.scanner = func(ctx context.Context, req app.Request) (app.Result, error) {
		if len(req.Roots) > 0 && req.Roots[0] == "slow" {
			select {
			case <-release:
			case <-ctx.Done():
				return app.Result{}, ctx.Err()
			}
			return app.Result{Report: report.Report{Root: "slow"}}, nil
		}
		return app.Result{Report: report.Report{Root: "fast", Total: 7}}, nil
	}

	do(t, s, http.MethodPost, "/api/scan?path=slow")
	do(t, s, http.MethodPost, "/api/scan?path=fast")
	close(release)

	got := waitFor(t, s, "done")
	rep, _ := got["report"].(map[string]any)
	// Two scans at once would double the disk traffic and leave the window
	// unable to say which result it is showing.
	if rep == nil || rep["root"] != "fast" {
		t.Errorf("report = %v, want the second scan", got["report"])
	}
}

func TestCancelStopsAScan(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	s := NewServer("test")
	s.scanner = func(ctx context.Context, _ app.Request) (app.Result, error) {
		close(started)
		<-ctx.Done()
		return app.Result{}, ctx.Err()
	}

	do(t, s, http.MethodPost, "/api/scan?path=C:/x")
	<-started

	if rec := do(t, s, http.MethodPost, "/api/cancel"); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel status = %d, want 204", rec.Code)
	}
	waitFor(t, s, "error")
}

func TestCloseStopsAScanInFlight(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	s := NewServer("test")
	s.scanner = func(ctx context.Context, _ app.Request) (app.Result, error) {
		close(started)
		<-ctx.Done()
		return app.Result{}, ctx.Err()
	}

	do(t, s, http.MethodPost, "/api/scan?path=C:/x")
	<-started

	// Shutting the window must not leave a walk reading the disk.
	s.Close()
	waitFor(t, s, "error")
}

func TestPing(t *testing.T) {
	t.Parallel()

	s := NewServer("test")
	s.lastPing.Store(time.Now().Add(-time.Hour).UnixMilli())

	if rec := do(t, s, http.MethodPost, "/api/ping"); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if s.Idle() > time.Second {
		t.Errorf("Idle() = %v after a ping", s.Idle())
	}

	// A heartbeat a prefetch could trigger would keep the process alive
	// after the window was gone.
	if rec := do(t, s, http.MethodGet, "/api/ping"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET ping status = %d, want 405", rec.Code)
	}
}

func TestRejectsForeignHost(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodGet, "/api/meta", nil)
	req.Host = "evil.example.com"
	rec := httptest.NewRecorder()

	NewServer("test").Handler().ServeHTTP(rec, req)

	// The listener is on loopback, so this covers the other case: a page
	// on the internet pointing a hostname at 127.0.0.1 and having the
	// browser ask on its behalf. This server will measure any folder.
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

func TestAtoiOr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want int
	}{
		{"", 6}, {"3", 3}, {" 3 ", 3}, {"0", 0}, {"-1", 6}, {"deep", 6},
	}
	for _, tc := range tests {
		if got := atoiOr(tc.in, 6); got != tc.want {
			t.Errorf("atoiOr(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
