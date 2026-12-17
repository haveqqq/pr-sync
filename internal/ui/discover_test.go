package ui_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haveqqq/pr-sync/internal/core"
	"github.com/haveqqq/pr-sync/internal/ui"
)

// discoverCollector counts scans and delegates to fn.
type discoverCollector struct {
	calls atomic.Int32
	fn    func(context.Context) core.Report
}

func (d *discoverCollector) Discover(ctx context.Context) core.Report {
	d.calls.Add(1)
	return d.fn(ctx)
}

// sampleReport is one scan with every shape the page reads: an actionable
// issue, a skipped one, a healthy repository and a repository that failed.
func sampleReport() core.Report {
	when := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	return core.Report{
		GeneratedAt: when,
		Options:     core.ReportOptions{Labels: []string{"good-first-issue"}, Limit: 30, WindowDays: 30},
		Repos: []core.RepoResult{
			{Repo: "acme/widgets", Status: "ok", Merged30: 5, IssuesScanned: 2, Actionable: 1, Skipped: 1},
			{Repo: "bad/issues", Status: "unverified", Error: "gh: HTTP 404: Not Found"},
		},
		Issues: []core.Finding{{
			Rank: 1, Repo: "acme/widgets", Number: 5, Title: "actionable", URL: "https://github.com/acme/widgets/issues/5",
			Status: "ok", CreatedAt: when.Add(-48 * time.Hour), UpdatedAt: when.Add(-2 * time.Hour),
			Comments: 2, Labels: []string{"good-first-issue"}, Assignees: []string{}, LinkedPRs: []core.LinkedPR{},
			Merged30: 5, Score: 5, Reason: "unclaimed; no linked PR", Reasons: []string{"unclaimed"},
		}},
		Skipped: []core.Finding{{
			Repo: "acme/widgets", Number: 6, Title: "claimed", URL: "https://github.com/acme/widgets/issues/6",
			Status: "ok", UpdatedAt: when.Add(-3 * time.Hour), Labels: []string{}, Assignees: []string{"alice"},
			Claimed: true, ClaimSource: "assignee", ClaimedBy: "alice", LinkedPRs: []core.LinkedPR{},
			Merged30: 5, Score: 5, Reason: "claimed: assigned to @alice",
		}},
		Errors: []core.RepoError{{Repo: "bad/issues", Error: "gh: HTTP 404: Not Found"}},
	}
}

func TestDiscoverJSONServesIssueRadarReport(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	d := &discoverCollector{fn: func(context.Context) core.Report { return sampleReport() }}
	h := ui.NewServer(ui.Options{
		Collect:  func(context.Context) (core.Collection, error) { return core.Collection{}, nil },
		Discover: d.Discover,
		Interval: 30 * time.Second, Now: clk.Now,
	}).Handler()

	rec := serve(h, http.MethodGet, "/api/discover")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/discover = %d\n%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q", ct)
	}
	// The body is the scan itself: same keys as `pr-sync discover --json`.
	top := decodeObject(t, rec.Body.Bytes())
	if got, want := strings.Join(sortedKeysOf(top), ","), "errors,generated_at,issues,options,repos,skipped"; got != want {
		t.Fatalf("discover body keys = %s, want %s", got, want)
	}
	issues, _ := top["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v", top["issues"])
	}
	if d.calls.Load() != 1 {
		t.Fatalf("scans = %d, want 1", d.calls.Load())
	}

	// Cached inside the interval, forced by ?refresh=1.
	serve(h, http.MethodGet, "/api/discover")
	if d.calls.Load() != 1 {
		t.Fatalf("cached GET rescanned: scans = %d", d.calls.Load())
	}
	serve(h, http.MethodGet, "/api/discover?refresh=1")
	if d.calls.Load() != 2 {
		t.Fatalf("refresh did not rescan: scans = %d", d.calls.Load())
	}
}

func TestDiscoverUsesItsOwnInterval(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	d := &discoverCollector{fn: func(context.Context) core.Report { return sampleReport() }}
	h := ui.NewServer(ui.Options{
		Collect:          func(context.Context) (core.Collection, error) { return core.Collection{}, nil },
		Discover:         d.Discover,
		Interval:         30 * time.Second,
		DiscoverInterval: 5 * time.Minute,
		Now:              clk.Now,
	}).Handler()

	serve(h, http.MethodGet, "/api/discover")
	clk.Advance(2 * time.Minute) // past the status TTL, inside the discover TTL
	serve(h, http.MethodGet, "/api/discover")
	if d.calls.Load() != 1 {
		t.Fatalf("discover rescanned inside DiscoverInterval: scans = %d", d.calls.Load())
	}
	clk.Advance(4 * time.Minute)
	serve(h, http.MethodGet, "/api/discover")
	if d.calls.Load() != 2 {
		t.Fatalf("discover did not rescan after DiscoverInterval: scans = %d", d.calls.Load())
	}
}

func TestDiscoverAndStatusCachesAreIndependent(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	c := &collector{fn: func(context.Context) (core.Collection, error) { return sampleCollection(), nil }}
	d := &discoverCollector{fn: func(context.Context) core.Report { return sampleReport() }}
	h := ui.NewServer(ui.Options{Collect: c.Collect, Discover: d.Discover, Interval: time.Minute, Now: clk.Now}).Handler()

	serve(h, http.MethodGet, "/api/status")
	serve(h, http.MethodGet, "/api/discover")
	serve(h, http.MethodGet, "/api/status")
	serve(h, http.MethodGet, "/api/discover")
	if c.calls.Load() != 1 || d.calls.Load() != 1 {
		t.Fatalf("switching views recollected: status=%d discover=%d", c.calls.Load(), d.calls.Load())
	}
}

func TestDiscoverUnavailableIsNotFound(t *testing.T) {
	h := ui.NewServer(ui.Options{
		Collect: func(context.Context) (core.Collection, error) { return core.Collection{}, nil },
	}).Handler()
	if rec := serve(h, http.MethodGet, "/api/discover"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/discover without a collector = %d, want 404", rec.Code)
	}
}

func TestDiscoverRouteIsGetOnly(t *testing.T) {
	d := &discoverCollector{fn: func(context.Context) core.Report { return sampleReport() }}
	h := ui.NewServer(ui.Options{
		Collect:  func(context.Context) (core.Collection, error) { return core.Collection{}, nil },
		Discover: d.Discover,
	}).Handler()
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		if rec := serve(h, method, "/api/discover"); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/discover = %d, want 405", method, rec.Code)
		}
	}
	if d.calls.Load() != 0 {
		t.Errorf("a rejected method still scanned: calls = %d", d.calls.Load())
	}
}

func TestDiscoverTimeoutKeepsJSONShape(t *testing.T) {
	finished := make(chan struct{})
	d := &discoverCollector{fn: func(ctx context.Context) core.Report {
		<-ctx.Done()
		close(finished)
		return core.Report{}
	}}
	h := ui.NewServer(ui.Options{
		Collect:        func(context.Context) (core.Collection, error) { return core.Collection{}, nil },
		Discover:       d.Discover,
		Interval:       time.Minute,
		RequestTimeout: 20 * time.Millisecond,
		CollectTimeout: 150 * time.Millisecond,
	}).Handler()

	rec := serve(h, http.MethodGet, "/api/discover")
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("timed-out GET = %d, want 504\n%s", rec.Code, rec.Body.String())
	}
	body := decodeObject(t, rec.Body.Bytes())
	if msg, _ := body["error"].(string); msg == "" {
		t.Fatalf("timeout body has no error text: %s", rec.Body.String())
	}
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("collector context was not cancelled by CollectTimeout")
	}
}

// ---------- helpers ----------

func decodeObject(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, raw)
	}
	return m
}

func sortedKeysOf(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
