// Package ui serves the window: a small HTTP server bound to loopback and an
// interface compiled into the binary.
//
// A scan of a large tree takes tens of seconds, which is too long to hold a
// request open and say nothing. So a scan is a job: start it, poll it, read
// the report when it is done. That also means closing the window cannot leave
// a walk running forever, since the job is cancelled with the server.
package ui

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Persik17/diskmap/internal/app"
	"github.com/Persik17/diskmap/internal/scan"
	"github.com/Persik17/diskmap/internal/volume"
)

// Server answers the window.
type Server struct {
	version string
	mux     *http.ServeMux

	lastPing atomic.Int64

	mu      sync.Mutex
	job     *job
	nextID  int64
	scanner func(context.Context, app.Request) (app.Result, error)
}

type job struct {
	id       int64
	path     string
	cancel   context.CancelFunc
	done     bool
	err      string
	progress scan.Progress
	result   app.Result
	started  time.Time
}

// NewServer builds the server and its routes.
func NewServer(version string) *Server {
	s := &Server{version: version, mux: http.NewServeMux(), scanner: app.Run}
	s.lastPing.Store(time.Now().UnixMilli())

	s.mux.Handle("/", http.FileServer(http.FS(staticFS())))
	s.mux.HandleFunc("/api/meta", s.handleMeta)
	s.mux.HandleFunc("/api/scan", s.handleScan)
	s.mux.HandleFunc("/api/status", s.handleStatus)
	s.mux.HandleFunc("/api/cancel", s.handleCancel)
	s.mux.HandleFunc("/api/ping", s.handlePing)

	return s
}

// Handler returns the routes behind a guard.
func (s *Server) Handler() http.Handler { return loopbackOnly(s.mux) }

// Idle is how long since the window last said it was there.
func (s *Server) Idle() time.Duration {
	return time.Since(time.UnixMilli(s.lastPing.Load()))
}

// Close cancels a scan still in flight, so shutting the window down does not
// leave a walk reading the disk.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.job != nil && s.job.cancel != nil {
		s.job.cancel()
	}
}

// loopbackOnly rejects anything not addressed to this machine. The listener
// is already bound to 127.0.0.1; this covers a page on the internet pointing
// a hostname at it and asking the browser to do the talking.
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		switch strings.ToLower(host) {
		case "localhost", "127.0.0.1", "[::1]", "::1":
			next.ServeHTTP(w, r)
		default:
			http.Error(w, "forbidden", http.StatusForbidden)
		}
	})
}

func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.lastPing.Store(time.Now().UnixMilli())
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMeta(w http.ResponseWriter, _ *http.Request) {
	// The volumes come back instantly, so the window has the real numbers
	// on screen before the walk has read a single directory.
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     s.version,
		"suggestions": app.Suggestions(),
		"volumes":     volume.List(),
	})
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	q := r.URL.Query()
	req := app.Request{
		MaxDepth: atoiOr(q.Get("depth"), 6),
		TopDirs:  atoiOr(q.Get("top"), 30),
	}
	// No path means the whole machine, which is what opening the window
	// does. A folder is the narrower case, reached by drilling in.
	if p := strings.TrimSpace(q.Get("path")); p != "" {
		req.Roots = []string{p}
	}

	s.mu.Lock()
	// One scan at a time. Starting a second would double the disk traffic
	// and leave the window unable to say which result it is showing.
	if s.job != nil && s.job.cancel != nil {
		s.job.cancel()
	}
	s.nextID++
	label := "this machine"
	if len(req.Roots) > 0 {
		label = req.Roots[0]
	}
	j := &job{id: s.nextID, path: label, started: time.Now()}
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel = cancel
	s.job = j
	scanner := s.scanner
	s.mu.Unlock()

	req.Progress = func(p scan.Progress) {
		s.mu.Lock()
		if s.job == j {
			j.progress = p
		}
		s.mu.Unlock()
	}

	go func() {
		rep, err := scanner(ctx, req)

		s.mu.Lock()
		defer s.mu.Unlock()
		if s.job != j {
			return // superseded by a newer scan
		}
		j.done = true
		if err != nil {
			j.err = err.Error()
			return
		}
		j.result = rep
	}()

	writeJSON(w, http.StatusAccepted, map[string]any{"id": j.id})
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.job == nil {
		writeJSON(w, http.StatusOK, map[string]any{"state": "idle"})
		return
	}

	j := s.job
	switch {
	case !j.done:
		writeJSON(w, http.StatusOK, map[string]any{
			"state":   "running",
			"id":      j.id,
			"path":    j.path,
			"elapsed": time.Since(j.started).Milliseconds(),
			"files":   j.progress.Files,
			"dirs":    j.progress.Dirs,
			"bytes":   j.progress.Bytes,
			"current": j.progress.Current,
		})
	case j.err != "":
		writeJSON(w, http.StatusOK, map[string]any{"state": "error", "id": j.id, "error": j.err})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"state": "done", "id": j.id, "report": j.result})
	}
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s.mu.Lock()
	if s.job != nil && s.job.cancel != nil {
		s.job.cancel()
	}
	s.mu.Unlock()

	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func atoiOr(s string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return fallback
	}
	return n
}
