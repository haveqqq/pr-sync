package ui

import (
	"strings"
	"testing"
)

// TestViewControlsAreWired pins the two interactions the panel gained: the
// summary chips filter the list locally, and the header buttons sort it. Both
// redraw from the cached response, so neither costs a request.
func TestViewControlsAreWired(t *testing.T) {
	_, page := pageWithTable(t)
	for _, want := range []string{
		// Chips are buttons that carry their bucket and toggle aria-pressed.
		"createElement('button')",
		"chip.setAttribute('data-filter'",
		"chip.setAttribute('aria-pressed'",
		"toggleFilter",
		"filterKey",
		"[aria-pressed=\"true\"]",
		// Header buttons: four columns, a direction and a reset to the default
		// order on the third click.
		`id="sortbar"`,
		`data-sort="repo"`,
		`data-sort="number"`,
		`data-sort="updated"`,
		`data-sort="behind"`,
		"toggleSort",
		"aria-sort",
		"sortState",
		// Sorting/filtering must stay local: no fetch on click.
		"visibleRows",
		"bucketOf",
		"sortRows",
		// The row lists the failed checks the server already judged.
		"failed_checks",
		"renderFailed",
		"list.slice(0, 3)",
		"moreChecks",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	// Filter and sort clicks stay local: there is one fetch helper, its routes
	// come from one map, and the poll follows the visible view.
	if n := strings.Count(page, "fetch("); n != 1 {
		t.Errorf("page has %d fetch call sites, want 1 shared loader", n)
	}
	for _, want := range []string{
		"VIEW_ENDPOINTS = { status: '/api/status', discover: '/api/discover' }",
		"load('status', false)",
		"load('discover', false)",
		"load(view, false)",
		"load(view, true)",
		"setView",
		`data-view="discover"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q", want)
		}
	}
}

// TestDiscoverViewIsWired pins the second view: a tab pair swaps sections, the
// scan is fetched only when the tab is opened, refresh and poll follow the
// visible view, and the issue cards and repository table are redrawn from the
// same cached report the CLI prints.
func TestDiscoverViewIsWired(t *testing.T) {
	_, page := pageWithTable(t)
	for _, want := range []string{
		`data-view="status"`,
		`data-view="discover"`,
		`id="statusView"`,
		`id="discoverView"`,
		`id="discoverSummary"`,
		`id="discoverErrors"`,
		`id="discoverEmpty"`,
		`id="discoverList"`,
		`id="discoverRepoRows"`,
		// The scan loads on first open, not on page load.
		"if (!discoverLoaded && !busy) load('discover', false)",
		// Rendering reads the report fields the CLI and /api/discover serve.
		"renderDiscover",
		"discoverCard",
		"discoverRepoRow",
		"merged30_capped",
		"comments_truncated",
		"generated_at",
		"skipped",
		// Read-only: no writes, no extra assets, no third server.
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	// The view only ever fetches the two documented routes.
	for _, forbidden := range []string{"/api/report", "/api/discover/refresh"} {
		if strings.Contains(page, forbidden) {
			t.Errorf("page fetches %q, which the pr-sync server does not serve", forbidden)
		}
	}
}
