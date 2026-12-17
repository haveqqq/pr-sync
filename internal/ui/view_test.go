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
	// A chip or header click must not reload: the only two fetches are the
	// initial load and the poll timer.
	if n := strings.Count(page, "load('/api/status"); n != 2 {
		t.Errorf("page fetches status %d times, want 2 (initial load + poll)", n)
	}
}
