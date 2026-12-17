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

// Discoverer fetches one fresh issue scan.
type Discoverer func(ctx context.Context) core.Report

// Options tunes a panel server. Zero values pick sensible defaults.
type Options struct {
	Collect          Collector
	Discover         Discoverer    // optional: enables the discover view
	Interval         time.Duration // status cache lifetime, also the page's poll interval (default 30s)
	DiscoverInterval time.Duration // discover cache lifetime (default 5m: one scan is many gh calls)
	Now              func() time.Time
	CollectTimeout   time.Duration // upper bound for one collection (default 90s)
	RequestTimeout   time.Duration // upper bound for one request waiting on a collection (default 95s)
}

type statusResponse struct {
	PRs             []core.Row      `json:"prs"`
	Errors          []core.RowError `json:"errors"`
	GeneratedAt     time.Time       `json:"generated_at"`
	IntervalSeconds float64         `json:"interval_seconds"`
	Summary         core.Summary    `json:"summary"`
	Error           string          `json:"error,omitempty"`
}

// errorResponse is the body of a request that could not be served; success
// responses keep their own shape (statusResponse / core.Report).
type errorResponse struct {
	Error string `json:"error"`
}

// snapshot is one cached response plus the timestamp its TTL is measured from.
type snapshot[T any] struct {
	resp T
	at   time.Time
	code int
}

// cache holds one endpoint's latest response and shares a single in-flight
// fetch between concurrent callers, so N open tabs cost one collection.
type cache[T any] struct {
	mu       sync.Mutex
	last     *snapshot[T]
	inflight chan struct{}

	interval time.Duration
	now      func() time.Time
	timeout  time.Duration
	fetch    func(ctx context.Context) snapshot[T]
}

// Server caches the latest responses and serves the panel and its JSON API.
type Server struct {
	mux      *http.ServeMux
	status   *cache[statusResponse]
	discover *cache[core.Report]
}

// NewServer returns a Server; Collect must be non-nil, Discover is optional.
func NewServer(opts Options) *Server {
	interval := opts.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	discoverInterval := opts.DiscoverInterval
	if discoverInterval <= 0 {
		discoverInterval = 5 * time.Minute
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	collectTimeout := opts.CollectTimeout
	if collectTimeout <= 0 {
		collectTimeout = 90 * time.Second
	}
	requestTimeout := opts.RequestTimeout
	if requestTimeout <= 0 {
		requestTimeout = 95 * time.Second
	}

	s := &Server{}
	s.status = &cache[statusResponse]{
		interval: interval,
		now:      now,
		timeout:  collectTimeout,
		fetch: func(ctx context.Context) snapshot[statusResponse] {
			return fetchStatus(ctx, opts.Collect, now, interval)
		},
	}
	if opts.Discover != nil {
		s.discover = &cache[core.Report]{
			interval: discoverInterval,
			now:      now,
			timeout:  collectTimeout,
			fetch: func(ctx context.Context) snapshot[core.Report] {
				rep := opts.Discover(ctx)
				at := rep.GeneratedAt
				if at.IsZero() {
					at = now()
				}
				return snapshot[core.Report]{resp: rep, at: at, code: http.StatusOK}
			},
		}
	}

	s.mux = http.NewServeMux()
	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		respond(w, r, s.status, requestTimeout, wantsRefresh(r), s.statusError)
	})
	s.mux.HandleFunc("POST /api/refresh", func(w http.ResponseWriter, r *http.Request) {
		respond(w, r, s.status, requestTimeout, true, s.statusError)
	})
	if s.discover != nil {
		s.mux.HandleFunc("GET /api/discover", func(w http.ResponseWriter, r *http.Request) {
			respond(w, r, s.discover, requestTimeout, wantsRefresh(r), discoverError)
		})
	}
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

// wantsRefresh reports whether the query string asks for a forced fetch.
func wantsRefresh(r *http.Request) bool {
	q := r.URL.Query().Get("refresh")
	return q == "1" || q == "true"
}

// respond serves one cached endpoint. A request that never completes keeps the
// endpoint's own body shape (the page reads the error field either way).
func respond[T any](w http.ResponseWriter, r *http.Request, c *cache[T], requestTimeout time.Duration,
	force bool, errBody func(string) any) {
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	snap, err := c.get(ctx, force)
	if err != nil {
		writeJSON(w, http.StatusGatewayTimeout, errBody("timed out waiting for the collection: "+err.Error()))
		return
	}
	writeJSON(w, snap.code, snap.resp)
}

// statusError is the status-shaped body for a request that never completed.
func (s *Server) statusError(msg string) any {
	return statusResponse{
		PRs:             []core.Row{},
		Errors:          []core.RowError{},
		GeneratedAt:     s.status.now(),
		IntervalSeconds: s.status.interval.Seconds(),
		Error:           msg,
	}
}

// discoverError is the body of a discover request that never completed.
func discoverError(msg string) any { return errorResponse{Error: msg} }

// get returns the cached snapshot while it is fresh, otherwise waits for (or
// starts) one fetch. Concurrent callers share an in-flight fetch, and a forced
// refresh that arrives mid-fetch joins it too.
func (c *cache[T]) get(ctx context.Context, force bool) (snapshot[T], error) {
	c.mu.Lock()
	if !force && c.last != nil && c.now().Sub(c.last.at) < c.interval {
		snap := *c.last
		c.mu.Unlock()
		return snap, nil
	}
	ch := c.inflight
	if ch == nil {
		ch = make(chan struct{})
		c.inflight = ch
		go c.fill(ch)
	}
	c.mu.Unlock()

	select {
	case <-ch:
	case <-ctx.Done():
		return snapshot[T]{}, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return *c.last, nil
}

// fill runs one fetch on its own timeout so a disconnecting client cannot
// abort work other requests are waiting on.
func (c *cache[T]) fill(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	snap := c.fetch(ctx)

	c.mu.Lock()
	c.last = &snap
	c.inflight = nil
	c.mu.Unlock()
	close(done)
}

// fetchStatus turns one collection into the status body, keeping the empty
// slices and the error text the page expects.
func fetchStatus(ctx context.Context, collect Collector, now func() time.Time, interval time.Duration) snapshot[statusResponse] {
	snap := snapshot[statusResponse]{
		code: http.StatusOK,
		at:   now(),
		resp: statusResponse{
			PRs:             []core.Row{},
			Errors:          []core.RowError{},
			GeneratedAt:     now(),
			IntervalSeconds: interval.Seconds(),
		},
	}
	coll, err := collect(ctx)
	if err != nil {
		snap.code = http.StatusBadGateway
		snap.resp.Error = err.Error()
		return snap
	}
	if coll.Rows != nil {
		snap.resp.PRs = coll.Rows
	}
	if coll.Errors != nil {
		snap.resp.Errors = coll.Errors
	}
	snap.resp.Summary = core.Summarize(coll.Rows)
	return snap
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
