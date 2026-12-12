package core_test

import (
	"testing"
	"time"

	"github.com/haveqqq/pr-sync/internal/core"
)

func TestCIFromChecks(t *testing.T) {
	cases := []struct {
		name   string
		checks []core.Check
		want   core.CIState
	}{
		{"empty is none", nil, core.CINone},
		{"all green", []core.Check{
			{TypeName: "CheckRun", Status: "COMPLETED", Conclusion: "SUCCESS"},
			{TypeName: "StatusContext", State: "SUCCESS"},
			{TypeName: "CheckRun", Status: "COMPLETED", Conclusion: "SKIPPED"},
		}, core.CIGreen},
		{"one failure wins", []core.Check{
			{TypeName: "CheckRun", Status: "COMPLETED", Conclusion: "SUCCESS"},
			{TypeName: "CheckRun", Status: "COMPLETED", Conclusion: "FAILURE"},
			{TypeName: "CheckRun", Status: "IN_PROGRESS"},
		}, core.CIFailing},
		{"status context error", []core.Check{
			{TypeName: "StatusContext", State: "ERROR"},
		}, core.CIFailing},
		{"timed out is failing", []core.Check{
			{TypeName: "CheckRun", Status: "COMPLETED", Conclusion: "TIMED_OUT"},
		}, core.CIFailing},
		{"running beats green", []core.Check{
			{TypeName: "CheckRun", Status: "COMPLETED", Conclusion: "SUCCESS"},
			{TypeName: "CheckRun", Status: "QUEUED"},
		}, core.CIPending},
		{"status pending", []core.Check{
			{TypeName: "StatusContext", State: "PENDING"},
		}, core.CIPending},
	}
	for _, tc := range cases {
		if got := core.CIFromChecks(tc.checks); got != tc.want {
			t.Errorf("%s: CIFromChecks = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCIFromRollup(t *testing.T) {
	if got, err := core.CIFromRollup(nil); err != nil || got != core.CINone {
		t.Fatalf("nil rollup = %q,%v", got, err)
	}
	if got, err := core.CIFromRollup([]byte("null")); err != nil || got != core.CINone {
		t.Fatalf("null rollup = %q,%v", got, err)
	}
	got, err := core.CIFromRollup([]byte(`[{"__typename":"CheckRun","status":"COMPLETED","conclusion":"FAILURE"}]`))
	if err != nil || got != core.CIFailing {
		t.Fatalf("json rollup = %q,%v", got, err)
	}
	if _, err := core.CIFromRollup([]byte(`"nope"`)); err == nil {
		t.Fatal("expected decode error for non-array rollup")
	}
}

func TestReviewFromDecision(t *testing.T) {
	cases := map[string]core.ReviewState{
		"APPROVED":          core.ReviewApproved,
		"CHANGES_REQUESTED": core.ReviewChanges,
		"REVIEW_REQUIRED":   core.ReviewRequired,
		"":                  core.ReviewNone,
		"SOMETHING_NEW":     core.ReviewUnknown,
	}
	for in, want := range cases {
		if got := core.ReviewFromDecision(in); got != want {
			t.Errorf("ReviewFromDecision(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestConflictFrom(t *testing.T) {
	cases := []struct {
		mergeable, state string
		want             core.ConflictState
	}{
		{"MERGEABLE", "CLEAN", core.ConflictNo},
		{"CONFLICTING", "DIRTY", core.ConflictYes},
		{"MERGEABLE", "DIRTY", core.ConflictYes},
		{"CONFLICTING", "", core.ConflictYes},
		{"UNKNOWN", "UNKNOWN", core.ConflictUnknown},
		{"", "", core.ConflictUnknown},
		{"MERGEABLE", "BEHIND", core.ConflictNo},
	}
	for _, tc := range cases {
		if got := core.ConflictFrom(tc.mergeable, tc.state); got != tc.want {
			t.Errorf("ConflictFrom(%q,%q) = %q, want %q", tc.mergeable, tc.state, got, tc.want)
		}
	}
}

func TestParseCompare(t *testing.T) {
	// Trimmed but structurally real compare payload: extra fields must be ignored.
	payload := []byte(`{
		"status":"diverged","ahead_by":3,"behind_by":17,"total_commits":20,
		"base_commit":{"sha":"aaa"},"merge_base_commit":{"sha":"bbb"},
		"commits":[{"sha":"ccc","commit":{"message":"x"}}]
	}`)
	got, err := core.ParseCompare(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got.AheadBy != 3 || got.BehindBy != 17 {
		t.Fatalf("ParseCompare = %+v", got)
	}
	if _, err := core.ParseCompare([]byte(`{"behind_by":-2}`)); err == nil {
		t.Fatal("expected error for negative counts")
	}
	if _, err := core.ParseCompare([]byte(`not json`)); err == nil {
		t.Fatal("expected error for garbage")
	}
}

func TestHumanAgo(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	cases := map[time.Time]string{
		now.Add(-10 * time.Second):   "now",
		now.Add(-7 * time.Minute):    "7m",
		now.Add(-3 * time.Hour):      "3h",
		now.Add(-5 * 24 * time.Hour): "5d",
		now.Add(time.Hour):           "now",
		{}:                           "?",
	}
	for in, want := range cases {
		if got := core.HumanAgo(now, in); got != want {
			t.Errorf("HumanAgo(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestRiskOfAndSort(t *testing.T) {
	mk := func(name string, behind int, conflict core.ConflictState, ci core.CIState, review core.ReviewState, updated int) core.Row {
		return core.Row{
			Ref:      core.Ref{Owner: "o", Repo: name, Number: 1},
			Conflict: conflict, CI: ci, Review: review, Behind: behind,
			Updated: time.Date(2026, 12, 12, 0, 0, updated, 0, time.UTC),
		}
	}
	rows := []core.Row{
		mk("waiting", 0, core.ConflictNo, core.CIGreen, core.ReviewRequired, 5),
		mk("behind-small", 2, core.ConflictNo, core.CIGreen, core.ReviewApproved, 4),
		mk("behind-big", 9, core.ConflictNo, core.CIGreen, core.ReviewNone, 3),
		mk("changes", 0, core.ConflictNo, core.CIGreen, core.ReviewChanges, 2),
		mk("cifail", 0, core.ConflictNo, core.CIFailing, core.ReviewNone, 1),
		mk("conflict", 0, core.ConflictYes, core.CIGreen, core.ReviewNone, 0),
		{Ref: core.Ref{Owner: "o", Repo: "broken", Number: 1}, Error: "boom", Behind: -1,
			Conflict: core.ConflictUnknown, CI: core.CIUnknown},
	}

	wantRisk := map[string]core.Risk{
		"conflict":     core.RiskConflict,
		"cifail":       core.RiskCIFailing,
		"changes":      core.RiskChanges,
		"behind-big":   core.RiskBehind,
		"behind-small": core.RiskBehind,
		"waiting":      core.RiskWaiting,
		"broken":       core.RiskFailed,
	}
	for _, r := range rows {
		if got := core.RiskOf(r); got != wantRisk[r.Ref.Repo] {
			t.Errorf("RiskOf(%s) = %v, want %v", r.Ref.Repo, got, wantRisk[r.Ref.Repo])
		}
	}

	core.SortRows(rows)
	wantOrder := []string{"conflict", "cifail", "changes", "behind-big", "behind-small", "waiting", "broken"}
	for i, want := range wantOrder {
		if got := rows[i].Ref.Repo; got != want {
			t.Fatalf("sort position %d = %q, want %q (order: %v)", i, got, want, repos(rows))
		}
	}
}

func TestSortRowsIsDeterministic(t *testing.T) {
	same := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	rows := []core.Row{
		{Ref: core.Ref{Owner: "o", Repo: "b", Number: 1}, Behind: 1, Updated: same},
		{Ref: core.Ref{Owner: "o", Repo: "a", Number: 2}, Behind: 1, Updated: same},
	}
	core.SortRows(rows)
	if rows[0].Ref.Repo != "a" {
		t.Fatalf("ties not broken by ref name: %v", repos(rows))
	}
}

func TestStatusLabels(t *testing.T) {
	if got := core.CIFailing.Label(); got != "fail" {
		t.Errorf("CIFailing label = %q", got)
	}
	if got := core.CIGreen.Label(); got != "pass" {
		t.Errorf("green label = %q", got)
	}
	if got := core.ReviewChanges.Label(); got != "changes" {
		t.Errorf("changes label = %q", got)
	}
	if got := core.ConflictYes.Label(); got != "CONFLICT" {
		t.Errorf("conflict label = %q", got)
	}
	if got := core.ConflictUnknown.Label(); got != "?" {
		t.Errorf("unknown conflict label = %q", got)
	}
	if got := core.CIUnknown.Label(); got != "?" {
		t.Errorf("unknown ci label = %q", got)
	}
	if got := core.CIPending.Label(); got != "run" {
		t.Errorf("pending label = %q", got)
	}
	if got := core.CINone.Label(); got != "none" {
		t.Errorf("none label = %q", got)
	}
	if got := core.ReviewNone.Label(); got != "none" {
		t.Errorf("review none label = %q", got)
	}
}

func repos(rows []core.Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Ref.Repo
	}
	return out
}
