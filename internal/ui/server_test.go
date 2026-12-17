package ui_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haveqqq/pr-sync/internal/core"
	"github.com/haveqqq/pr-sync/internal/ui"
)

// fakeClock drives the cache TTL without sleeping.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{t: t} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// collector counts calls and delegates to fn, so tests can inject a fake
// upstream instead of running gh.
type collector struct {
	calls atomic.Int32
	fn    func(context.Context) (core.Collection, error)
}

func (c *collector) Collect(ctx context.Context) (core.Collection, error) {
	c.calls.Add(1)
	return c.fn(ctx)
}

func sampleCollection() core.Collection {
	t1 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	return core.Collection{
		Rows: []core.Row{
			{
				Ref: core.Ref{Owner: "acme", Repo: "widget", Number: 2}, Repo: "acme/widget", Number: 2,
				Title: "conflicting PR", URL: "https://github.com/acme/widget/pull/2",
				Conflict: core.ConflictYes, CI: core.CIGreen, Review: core.ReviewNone, Behind: 3,
				Updated: t1, HeadBranch: "fix/conflict",
				Checks: []core.Check{{
					TypeName: "CheckRun", Name: "build", Status: "COMPLETED", Conclusion: "SUCCESS",
					DetailsURL: "https://example/build",
				}},
			},
			{
				Ref: core.Ref{Owner: "acme", Repo: "widget", Number: 9}, Repo: "acme/widget", Number: 9,
				Title: "broken lookup", URL: "https://github.com/acme/widget/pull/9",
				Conflict: core.ConflictUnknown, CI: core.CIUnknown, Review: core.ReviewUnknown, Behind: -1,
				Updated: t1.Add(-time.Hour), Error: "gh exploded",
			},
		},
		Errors: []core.RowError{{Ref: "acme/widget#9", Error: "gh exploded"}},
	}
}

// apiRow mirrors one row of the status --json output (Ref marshals to a
// string, so it cannot be decoded back into core.Row directly).
type apiRow struct {
	Ref          string             `json:"ref"`
	Repo         string             `json:"repo"`
	Number       int                `json:"number"`
	Title        string             `json:"title"`
	URL          string             `json:"url"`
	HeadBranch   string             `json:"head_branch"`
	Conflict     string             `json:"conflict"`
	CI           string             `json:"ci"`
	Review       string             `json:"review"`
	Behind       int                `json:"behind"`
	UpdatedAt    time.Time          `json:"updated_at"`
	Risk         string             `json:"risk"`
	WaitingOn    string             `json:"waiting_on"`
	LastActor    string             `json:"last_actor"`
	LastEvent    string             `json:"last_event"`
	LastActivity string             `json:"last_activity_at"`
	Checks       []core.Check       `json:"checks"`
	FailedChecks []core.FailedCheck `json:"failed_checks"`
	Error        string             `json:"error"`
}

type statusBody struct {
	PRs             []apiRow        `json:"prs"`
	Errors          []core.RowError `json:"errors"`
	GeneratedAt     time.Time       `json:"generated_at"`
	IntervalSeconds float64         `json:"interval_seconds"`
	Summary         core.Summary    `json:"summary"`
	Error           string          `json:"error"`
}

func serve(h http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func decodeStatus(t *testing.T, rec *httptest.ResponseRecorder) statusBody {
	t.Helper()
	var body statusBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON (HTTP %d): %v\n%s", rec.Code, err, rec.Body.String())
	}
	return body
}

func TestIndexServesEmbeddedOfflinePage(t *testing.T) {
	c := &collector{fn: func(context.Context) (core.Collection, error) { return sampleCollection(), nil }}
	h := ui.NewServer(ui.Options{Collect: c.Collect}).Handler()

	rec := serve(h, http.MethodGet, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"<!doctype html>", "pr-sync", "/api/status", "/api/refresh", "prefers-color-scheme",
		// Bilingual UI: the embedded translation table and the 中文 / EN switch.
		`id="i18n"`, `data-lang="zh"`, `data-lang="en"`, `aria-pressed`,
		"localStorage", "navigator.language",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("page missing %q", want)
		}
	}
	for _, external := range []string{"http://", "https://", "<script src", "<link"} {
		if strings.Contains(body, external) {
			t.Fatalf("page is not self-contained, found %q", external)
		}
	}
	if c.calls.Load() != 0 {
		t.Fatalf("serving the page called the collector %d times", c.calls.Load())
	}
}

func TestRoutingErrors(t *testing.T) {
	c := &collector{fn: func(context.Context) (core.Collection, error) { return sampleCollection(), nil }}
	h := ui.NewServer(ui.Options{Collect: c.Collect}).Handler()
	cases := []struct {
		method, target string
		want           int
	}{
		{http.MethodGet, "/nope", http.StatusNotFound},
		{http.MethodPost, "/", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/status", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/refresh", http.StatusMethodNotAllowed},
	}
	for _, tc := range cases {
		rec := serve(h, tc.method, tc.target)
		if rec.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.target, rec.Code, tc.want)
		}
	}
}

func TestStatusJSONAndCacheWithinInterval(t *testing.T) {
	start := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(start)
	c := &collector{fn: func(context.Context) (core.Collection, error) { return sampleCollection(), nil }}
	h := ui.NewServer(ui.Options{Collect: c.Collect, Interval: 30 * time.Second, Now: clk.Now}).Handler()

	rec := serve(h, http.MethodGet, "/api/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status = %d\n%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q", ct)
	}
	body := decodeStatus(t, rec)
	if c.calls.Load() != 1 {
		t.Fatalf("collector calls = %d, want 1", c.calls.Load())
	}
	if len(body.PRs) != 2 || len(body.Errors) != 1 {
		t.Fatalf("body = %+v", body)
	}
	first := body.PRs[0]
	if first.Ref != "acme/widget#2" || first.HeadBranch != "fix/conflict" {
		t.Fatalf("first row = %+v", first)
	}
	if len(first.Checks) != 1 || first.Checks[0].Name != "build" {
		t.Fatalf("first row checks = %+v", first.Checks)
	}
	if body.PRs[1].Ref != "acme/widget#9" || body.PRs[1].Error != "gh exploded" {
		t.Fatalf("second row = %+v", body.PRs[1])
	}
	if !body.GeneratedAt.Equal(start) {
		t.Fatalf("generated_at = %v, want %v", body.GeneratedAt, start)
	}
	if body.IntervalSeconds != (30 * time.Second).Seconds() {
		t.Fatalf("interval_seconds = %v", body.IntervalSeconds)
	}
	if want := (core.Summary{Open: 2, Conflict: 1, Unverified: 1}); body.Summary != want {
		t.Fatalf("summary = %+v, want %+v", body.Summary, want)
	}
	if body.Error != "" {
		t.Fatalf("error = %q", body.Error)
	}

	// Still inside the interval: served from cache, collector untouched.
	clk.Advance(29 * time.Second)
	rec = serve(h, http.MethodGet, "/api/status")
	if rec.Code != http.StatusOK || c.calls.Load() != 1 {
		t.Fatalf("cached GET: code=%d calls=%d", rec.Code, c.calls.Load())
	}
	cached := decodeStatus(t, rec)
	if !cached.GeneratedAt.Equal(start) {
		t.Fatalf("cached generated_at = %v, want %v", cached.GeneratedAt, start)
	}

	// At the interval boundary the cache is stale: collect again.
	clk.Advance(time.Second)
	rec = serve(h, http.MethodGet, "/api/status")
	if rec.Code != http.StatusOK || c.calls.Load() != 2 {
		t.Fatalf("stale GET: code=%d calls=%d", rec.Code, c.calls.Load())
	}
	fresh := decodeStatus(t, rec)
	if !fresh.GeneratedAt.Equal(clk.Now()) || !fresh.GeneratedAt.After(start) {
		t.Fatalf("fresh generated_at = %v, want %v", fresh.GeneratedAt, clk.Now())
	}
}

func TestStatusEmptyCollectionEncodesArrays(t *testing.T) {
	c := &collector{fn: func(context.Context) (core.Collection, error) { return core.Collection{}, nil }}
	h := ui.NewServer(ui.Options{Collect: c.Collect}).Handler()
	rec := serve(h, http.MethodGet, "/api/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status = %d", rec.Code)
	}
	text := rec.Body.String()
	if !strings.Contains(text, `"prs":[]`) || !strings.Contains(text, `"errors":[]`) {
		t.Fatalf("empty collection must encode [] not null: %s", text)
	}
	body := decodeStatus(t, rec)
	if body.Summary.Open != 0 {
		t.Fatalf("summary = %+v", body.Summary)
	}
}

func TestRefreshForcesRecollection(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	c := &collector{fn: func(context.Context) (core.Collection, error) { return sampleCollection(), nil }}
	h := ui.NewServer(ui.Options{Collect: c.Collect, Interval: 30 * time.Second, Now: clk.Now}).Handler()

	if rec := serve(h, http.MethodGet, "/api/status"); rec.Code != http.StatusOK || c.calls.Load() != 1 {
		t.Fatalf("initial GET: code=%d calls=%d", rec.Code, c.calls.Load())
	}

	rec := serve(h, http.MethodPost, "/api/refresh")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/refresh = %d\n%s", rec.Code, rec.Body.String())
	}
	if c.calls.Load() != 2 {
		t.Fatalf("refresh calls = %d, want 2", c.calls.Load())
	}
	if body := decodeStatus(t, rec); len(body.PRs) != 2 || body.Error != "" {
		t.Fatalf("refresh body = %+v", body)
	}

	// The refresh result is now the cache.
	if rec := serve(h, http.MethodGet, "/api/status"); rec.Code != http.StatusOK || c.calls.Load() != 2 {
		t.Fatalf("GET after refresh: code=%d calls=%d", rec.Code, c.calls.Load())
	}
	// ?refresh=1 forces; ?refresh=0 does not.
	if rec := serve(h, http.MethodGet, "/api/status?refresh=1"); rec.Code != http.StatusOK || c.calls.Load() != 3 {
		t.Fatalf("GET ?refresh=1: code=%d calls=%d", rec.Code, c.calls.Load())
	}
	if rec := serve(h, http.MethodGet, "/api/status?refresh=0"); rec.Code != http.StatusOK || c.calls.Load() != 3 {
		t.Fatalf("GET ?refresh=0: code=%d calls=%d", rec.Code, c.calls.Load())
	}
	if rec := serve(h, http.MethodGet, "/api/status?refresh=true"); rec.Code != http.StatusOK || c.calls.Load() != 4 {
		t.Fatalf("GET ?refresh=true: code=%d calls=%d", rec.Code, c.calls.Load())
	}
}

func TestCollectionErrorIsCachedJSON(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	c := &collector{fn: func(context.Context) (core.Collection, error) {
		return core.Collection{}, errors.New("gh: not logged in")
	}}
	h := ui.NewServer(ui.Options{Collect: c.Collect, Interval: 30 * time.Second, Now: clk.Now}).Handler()

	rec := serve(h, http.MethodGet, "/api/status")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("GET /api/status on collector error = %d, want 502", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if text := rec.Body.String(); !strings.Contains(text, `"prs":[]`) || !strings.Contains(text, `"errors":[]`) {
		t.Fatalf("error body must keep the JSON shape: %s", text)
	}
	body := decodeStatus(t, rec)
	if !strings.Contains(body.Error, "not logged in") {
		t.Fatalf("error = %q", body.Error)
	}
	if body.PRs == nil || len(body.PRs) != 0 {
		t.Fatalf("prs = %#v, want empty array", body.PRs)
	}
	if body.GeneratedAt.IsZero() || body.IntervalSeconds != 30 {
		t.Fatalf("generated_at=%v interval=%v", body.GeneratedAt, body.IntervalSeconds)
	}
	if c.calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", c.calls.Load())
	}

	// The failed attempt is cached for the interval too: no gh hammering.
	clk.Advance(10 * time.Second)
	rec = serve(h, http.MethodGet, "/api/status")
	if rec.Code != http.StatusBadGateway || c.calls.Load() != 1 {
		t.Fatalf("cached error: code=%d calls=%d", rec.Code, c.calls.Load())
	}
	// An explicit refresh retries immediately.
	rec = serve(h, http.MethodPost, "/api/refresh")
	if rec.Code != http.StatusBadGateway || c.calls.Load() != 2 {
		t.Fatalf("refresh error: code=%d calls=%d", rec.Code, c.calls.Load())
	}
}

func TestRequestTimeoutAndBoundedCollection(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	finished := make(chan struct{})
	c := &collector{fn: func(ctx context.Context) (core.Collection, error) {
		<-ctx.Done()
		close(finished)
		return core.Collection{}, ctx.Err()
	}}
	h := ui.NewServer(ui.Options{
		Collect: c.Collect, Interval: time.Minute, Now: clk.Now,
		RequestTimeout: 20 * time.Millisecond,
		CollectTimeout: 150 * time.Millisecond,
	}).Handler()

	rec := serve(h, http.MethodGet, "/api/status")
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("timed-out GET = %d, want 504\n%s", rec.Code, rec.Body.String())
	}
	body := decodeStatus(t, rec)
	if body.Error == "" {
		t.Fatal("timeout response has no error text")
	}
	if text := rec.Body.String(); !strings.Contains(text, `"prs":[]`) {
		t.Fatalf("timeout body must keep the JSON shape: %s", text)
	}

	// The background collection is bounded by CollectTimeout and fills the cache.
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("collector context was not cancelled by CollectTimeout")
	}
	rec = serve(h, http.MethodGet, "/api/status")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("GET after timed-out collection = %d, want 502", rec.Code)
	}
	if c.calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (timed-out result is cached)", c.calls.Load())
	}
}

func TestConcurrentRequestsShareOneCollection(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	release := make(chan struct{})
	c := &collector{fn: func(ctx context.Context) (core.Collection, error) {
		<-release
		return sampleCollection(), nil
	}}
	h := ui.NewServer(ui.Options{Collect: c.Collect, Interval: 30 * time.Second, Now: clk.Now}).Handler()

	const n = 5
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = serve(h, http.MethodGet, "/api/status").Code
		}(i)
	}
	deadline := time.Now().Add(2 * time.Second)
	for c.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(release)
	wg.Wait()

	if c.calls.Load() != 1 {
		t.Fatalf("concurrent requests triggered %d collections, want 1", c.calls.Load())
	}
	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("request %d = %d, want 200", i, code)
		}
	}
}

// TestStatusJSONCarriesViewFields pins the JSON keys the page filters, sorts
// and renders by: they are the contract between the collector and the panel.
func TestStatusJSONCarriesViewFields(t *testing.T) {
	when := time.Date(2026, 12, 17, 2, 0, 0, 0, time.UTC)
	c := &collector{fn: func(context.Context) (core.Collection, error) {
		return core.Collection{Rows: []core.Row{{
			Ref: core.Ref{Owner: "acme", Repo: "widget", Number: 5}, Repo: "acme/widget", Number: 5,
			Title: "blocked by an owner gate", URL: "https://github.com/acme/widget/pull/5",
			Conflict: core.ConflictNo, CI: core.CIBlocked, Review: core.ReviewRequired, Behind: 4,
			Updated:      when,
			Risk:         core.RiskBehind.String(),
			WaitingOn:    core.WaitMaintainer,
			LastActor:    "alice",
			LastEvent:    "review",
			LastActivity: &when,
			FailedChecks: []core.FailedCheck{{Name: "build", URL: "https://ci/build"}},
		}}}, nil
	}}
	h := ui.NewServer(ui.Options{Collect: c.Collect}).Handler()
	body := decodeStatus(t, serve(h, http.MethodGet, "/api/status"))
	if len(body.PRs) != 1 {
		t.Fatalf("prs = %+v", body.PRs)
	}
	row := body.PRs[0]
	if row.CI != "blocked_by_owner" || row.Risk != "behind" || row.WaitingOn != "maintainer" {
		t.Fatalf("row = %+v", row)
	}
	if row.LastActor != "alice" || row.LastEvent != "review" || row.LastActivity == "" {
		t.Fatalf("activity = %+v", row)
	}
	if len(row.FailedChecks) != 1 || row.FailedChecks[0].Name != "build" || row.FailedChecks[0].URL != "https://ci/build" {
		t.Fatalf("failed_checks = %+v", row.FailedChecks)
	}
	if body.Summary.CIBlocked != 1 || body.Summary.Behind != 1 {
		t.Fatalf("summary = %+v", body.Summary)
	}
}
