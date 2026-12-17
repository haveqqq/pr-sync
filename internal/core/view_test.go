package core_test

import (
	"testing"
	"time"

	"github.com/haveqqq/pr-sync/internal/core"
)

func viewRow(repo string, number, behind int, updated time.Time, conflict core.ConflictState, ci core.CIState, review core.ReviewState) core.Row {
	return core.Row{
		Ref: core.Ref{Owner: "o", Repo: repo, Number: number}, Repo: "o/" + repo, Number: number,
		Behind: behind, Updated: updated, Conflict: conflict, CI: ci, Review: review,
	}
}

func viewRows() []core.Row {
	t1 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	return []core.Row{
		viewRow("waiting", 1, 0, t1.Add(4*time.Hour), core.ConflictNo, core.CIGreen, core.ReviewRequired),
		viewRow("behind", 2, 9, t1.Add(3*time.Hour), core.ConflictNo, core.CIGreen, core.ReviewNone),
		viewRow("changes", 3, 0, t1.Add(2*time.Hour), core.ConflictNo, core.CIGreen, core.ReviewChanges),
		viewRow("cifail", 4, 0, t1.Add(1*time.Hour), core.ConflictNo, core.CIFailing, core.ReviewNone),
		viewRow("conflict", 5, 0, t1, core.ConflictYes, core.CIGreen, core.ReviewNone),
		// behind unknown: must sink in both directions.
		viewRow("unknown", 6, -1, time.Time{}, core.ConflictNo, core.CIGreen, core.ReviewNone),
	}
}

func TestRiskKeyMatchesRiskOf(t *testing.T) {
	want := map[string]core.FilterKey{
		"conflict": core.FilterConflict,
		"cifail":   core.FilterCIFailing,
		"changes":  core.FilterChanges,
		"behind":   core.FilterBehind,
		"waiting":  core.FilterWaiting,
		"unknown":  core.FilterWaiting,
	}
	for _, r := range viewRows() {
		if got := core.RiskKey(r); got != want[r.Ref.Repo] {
			t.Errorf("RiskKey(%s) = %q, want %q", r.Ref.Repo, got, want[r.Ref.Repo])
		}
	}
}

func TestFilterRows(t *testing.T) {
	rows := viewRows()
	names := func(rs []core.Row) []string {
		out := make([]string, len(rs))
		for i, r := range rs {
			out[i] = r.Ref.Repo
		}
		return out
	}
	cases := []struct {
		key  core.FilterKey
		want []string
	}{
		{core.FilterAll, []string{"waiting", "behind", "changes", "cifail", "conflict", "unknown"}},
		{core.FilterConflict, []string{"conflict"}},
		{core.FilterCIFailing, []string{"cifail"}},
		{core.FilterChanges, []string{"changes"}},
		{core.FilterBehind, []string{"behind"}},
		{core.FilterWaiting, []string{"waiting", "unknown"}},
		{core.FilterUnverified, []string{}},
	}
	for _, tc := range cases {
		got := names(core.FilterRows(rows, tc.key))
		if len(got) != len(tc.want) {
			t.Fatalf("FilterRows(%s) = %v, want %v", tc.key, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("FilterRows(%s) = %v, want %v", tc.key, got, tc.want)
			}
		}
	}
	if got := len(core.FilterRows(rows, "")); got != len(rows) {
		t.Fatalf("empty filter dropped rows: %d", got)
	}
}

func TestParseFilterKey(t *testing.T) {
	for _, in := range []string{"all", "conflict", "ci-failing", "ci_failing", "changes_requested", "behind", "waiting", "unverified", " CI_FAILING "} {
		if _, err := core.ParseFilterKey(in); err != nil {
			t.Errorf("ParseFilterKey(%q) = %v", in, err)
		}
	}
	if got, err := core.ParseFilterKey("ci_failing"); err != nil || got != core.FilterCIFailing {
		t.Fatalf("chip form = %q,%v", got, err)
	}
	if _, err := core.ParseFilterKey("nope"); err == nil {
		t.Fatal("expected an error for an unknown filter")
	}
}

func TestSortRowsBy(t *testing.T) {
	names := func(rs []core.Row) []string {
		out := make([]string, len(rs))
		for i, r := range rs {
			out[i] = r.Ref.Repo
		}
		return out
	}
	cases := []struct {
		name string
		col  core.SortColumn
		desc bool
		want []string
	}{
		// The default order stays the risk order, whatever asc/desc says.
		{"default", core.SortRisk, false, []string{"conflict", "cifail", "changes", "behind", "waiting", "unknown"}},
		{"default ignores desc", core.SortRisk, true, []string{"conflict", "cifail", "changes", "behind", "waiting", "unknown"}},
		{"repo asc", core.SortRepo, false, []string{"behind", "changes", "cifail", "conflict", "unknown", "waiting"}},
		{"repo desc", core.SortRepo, true, []string{"waiting", "unknown", "conflict", "cifail", "changes", "behind"}},
		{"number asc", core.SortNumber, false, []string{"waiting", "behind", "changes", "cifail", "conflict", "unknown"}},
		{"number desc", core.SortNumber, true, []string{"unknown", "conflict", "cifail", "changes", "behind", "waiting"}},
		// Last updated: newest first, unknown update time always last.
		{"updated desc puts unknown last", core.SortUpdated, true, []string{"waiting", "behind", "changes", "cifail", "conflict", "unknown"}},
		{"updated asc puts unknown last", core.SortUpdated, false, []string{"conflict", "cifail", "changes", "behind", "waiting", "unknown"}},
		// Behind: biggest first, unknown (-1) always last.
		{"behind desc puts unknown last", core.SortBehind, true, []string{"behind", "changes", "cifail", "conflict", "waiting", "unknown"}},
		{"behind asc puts unknown last", core.SortBehind, false, []string{"changes", "cifail", "conflict", "waiting", "behind", "unknown"}},
	}
	for _, tc := range cases {
		rows := viewRows()
		core.SortRowsBy(rows, tc.col, tc.desc)
		got := names(rows)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %v", tc.name, got)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: order = %v, want %v", tc.name, got, tc.want)
			}
		}
	}
}

func TestSortRowsByIsDeterministic(t *testing.T) {
	same := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	rows := []core.Row{
		viewRow("b", 1, 1, same, core.ConflictNo, core.CIGreen, core.ReviewNone),
		viewRow("a", 2, 1, same, core.ConflictNo, core.CIGreen, core.ReviewNone),
	}
	core.SortRowsBy(rows, core.SortUpdated, false)
	if rows[0].Ref.Repo != "a" {
		t.Fatalf("ties not broken by ref: %v", rows[0].Ref)
	}
	if _, err := core.ParseSortColumn("behind"); err != nil {
		t.Fatalf("ParseSortColumn(behind) = %v", err)
	}
	if _, err := core.ParseSortColumn("nope"); err == nil {
		t.Fatal("expected an error for an unknown column")
	}
}
