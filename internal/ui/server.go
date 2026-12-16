// Package ui serves the local pr-sync web panel.
package ui

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/haveqqq/pr-sync/internal/core"
)

//go:embed index.html
var indexHTML []byte

// Collector fetches one fresh status collection.
type Collector func(ctx context.Context) (core.Collection, error)

// Options tunes a panel server. Zero values pick sensible defaults.
type Options struct {
	Collect        Collector
	Interval       time.Duration // cache lifetime, also advertised to the page as its poll interval (default 30s)
	Now            func() time.Time
	CollectTimeout time.Duration // upper bound for one collection (default 90s)
	RequestTimeout time.Duration // upper bound for one request waiting on a collection (default 95s)
}

type statusResponse struct {
	PRs             []core.Row      `json:"prs"`
	Errors          []core.RowError `json:"errors"`
	GeneratedAt     time.Time       `json:"generated_at"`
	IntervalSeconds float64         `json:"interval_seconds"`
	Summary         core.Summary    `json:"summary"`
	Error           string          `json:"error,omitempty"`
}

type snapshot struct {
	resp statusResponse
	code int
}

// Server caches the latest collection and serves the panel and its JSON API.
type Server struct {
	collect        Collector
	interval       time.Duration
	now            func() time.Time
	collectTimeout time.Duration
	requestTimeout time.Duration
	mux            *http.ServeMux

	mu       sync.Mutex
	last     *snapshot
	inflight chan struct{}
}

// NewServer returns a Server; Collect must be non-nil.
func NewServer(opts Options) *Server {
	s := &Server{
		collect:        opts.Collect,
		interval:       opts.Interval,
		now:            opts.Now,
		collectTimeout: opts.CollectTimeout,
		requestTimeout: opts.RequestTimeout,
	}
	if s.interval <= 0 {
		s.interval = 30 * time.Second
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.collectTimeout <= 0 {
		s.collectTimeout = 90 * time.Second
	}
	if s.requestTimeout <= 0 {
		s.requestTimeout = 95 * time.Second
	}
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /api/status", s.handleStatus)
	s.mux.HandleFunc("POST /api/refresh", s.handleRefresh)
	return s
}

// Handler is the HTTP handler for the page and its API.
func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) handleIndex(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(indexHTML)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("refresh")
	s.respond(w, r, q == "1" || q == "true")
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	s.respond(w, r, true)
}

func (s *Server) respond(w http.ResponseWriter, r *http.Request, force bool) {
	ctx, cancel := context.WithTimeout(r.Context(), s.requestTimeout)
	defer cancel()
	snap, err := s.get(ctx, force)
	if err != nil {
		writeJSON(w, http.StatusGatewayTimeout, s.errorResponse("timed out waiting for PR collection: "+err.Error()))
		return
	}
	writeJSON(w, snap.code, snap.resp)
}

func (s *Server) errorResponse(msg string) statusResponse {
	return statusResponse{
		PRs:             []core.Row{},
		Errors:          []core.RowError{},
		GeneratedAt:     s.now(),
		IntervalSeconds: s.interval.Seconds(),
		Error:           msg,
	}
}

// get returns the cached snapshot when it is still fresh, otherwise waits for
// (or starts) one collection. Concurrent callers share an in-flight
// collection; a forced refresh that arrives mid-collection joins it too.
func (s *Server) get(ctx context.Context, force bool) (snapshot, error) {
	s.mu.Lock()
	if !force && s.last != nil && s.now().Sub(s.last.resp.GeneratedAt) < s.interval {
		snap := *s.last
		s.mu.Unlock()
		return snap, nil
	}
	ch := s.inflight
	if ch == nil {
		ch = make(chan struct{})
		s.inflight = ch
		go s.collectInto(ch)
	}
	s.mu.Unlock()

	select {
	case <-ch:
	case <-ctx.Done():
		return snapshot{}, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.last, nil
}

// collectInto runs one collection on its own timeout so a disconnecting
// client cannot abort work other requests are waiting on.
func (s *Server) collectInto(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), s.collectTimeout)
	defer cancel()
	coll, err := s.collect(ctx)

	snap := snapshot{
		code: http.StatusOK,
		resp: statusResponse{
			PRs:             []core.Row{},
			Errors:          []core.RowError{},
			GeneratedAt:     s.now(),
			IntervalSeconds: s.interval.Seconds(),
		},
	}
	if err != nil {
		snap.code = http.StatusBadGateway
		snap.resp.Error = err.Error()
	} else {
		if coll.Rows != nil {
			snap.resp.PRs = coll.Rows
		}
		if coll.Errors != nil {
			snap.resp.Errors = coll.Errors
		}
		snap.resp.Summary = core.Summarize(coll.Rows)
	}

	s.mu.Lock()
	s.last = &snap
	s.inflight = nil
	s.mu.Unlock()
	close(done)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
