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

// ---- CI judgement: newest run per check name, dirty data, owner gates ----

func ts(min int) time.Time { return time.Date(2026, 12, 17, 2, min, 0, 0, time.UTC) }

func TestCIFromChecksNewestRunPerNameWins(t *testing.T) {
	run := func(name, conclusion string, at time.Time, url string) core.Check {
		return core.Check{TypeName: "CheckRun", Name: name, Status: "COMPLETED",
			Conclusion: conclusion, CompletedAt: at, DetailsURL: url}
	}
	url := func(n string, id string) string {
		return "https://github.com/o/r/actions/runs/" + id + "/job/1"
	}
	cases := []struct {
		name   string
		checks []core.Check
		want   core.CIState
	}{
		// Real case: desktop-cc-gui#1651 — a cancelled run superseded by a rerun.
		{"cancelled run superseded by success", []core.Check{
			run("frontend-invariants", "CANCELLED", ts(52), url("frontend-invariants", "49962880245")),
			run("frontend-invariants", "SUCCESS", ts(53), url("frontend-invariants", "49962928586")),
			run("check-base-branch", "SUCCESS", ts(52), url("check-base-branch", "49962880243")),
		}, core.CIGreen},
		// Same shape without timestamps: the later entry in the list is the newest.
		{"no timestamps falls back to list order", []core.Check{
			run("frontend-invariants", "CANCELLED", time.Time{}, url("frontend-invariants", "49962880245")),
			run("frontend-invariants", "SUCCESS", time.Time{}, url("frontend-invariants", "49962928586")),
		}, core.CIGreen},
		{"newest run is the red one", []core.Check{
			run("build", "SUCCESS", ts(10), ""),
			run("build", "FAILURE", ts(20), ""),
		}, core.CIFailing},
		{"rerun in flight beats older success", []core.Check{
			run("build", "SUCCESS", ts(10), ""),
			{TypeName: "CheckRun", Name: "build", Status: "IN_PROGRESS", StartedAt: ts(20)},
		}, core.CIPending},
		{"stale run is ignored", []core.Check{
			{TypeName: "CheckRun", Name: "build", Status: "COMPLETED", Conclusion: "STALE", CompletedAt: ts(5)},
			run("build", "SUCCESS", ts(10), ""),
		}, core.CIGreen},
		{"every run cancelled is no verdict", []core.Check{
			run("build", "CANCELLED", ts(5), ""),
		}, core.CIPending},
	}
	for _, tc := range cases {
		if got := core.CIFromChecks(tc.checks); got != tc.want {
			t.Errorf("%s: CIFromChecks = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCIFromChecksInFlightIsNotAFailure(t *testing.T) {
	cases := []struct {
		name   string
		checks []core.Check
		want   core.CIState
	}{
		// Real case: t8y2/dbx#17212 — many checks still running, conclusion null.
		{"null conclusions are pending", []core.Check{
			{TypeName: "CheckRun", Name: "rust-fmt-clippy", Status: "IN_PROGRESS"},
			{TypeName: "CheckRun", Name: "rust-test", Status: "COMPLETED", Conclusion: ""},
			{TypeName: "CheckRun", Name: "queued", Status: "QUEUED"},
			{TypeName: "CheckRun", Name: "frontend", Status: "COMPLETED", Conclusion: "SUCCESS"},
		}, core.CIPending},
		{"red wins over running", []core.Check{
			{TypeName: "CheckRun", Name: "rust-fmt-clippy", Status: "IN_PROGRESS"},
			{TypeName: "CheckRun", Name: "cnb", Status: "COMPLETED", Conclusion: "FAILURE"},
		}, core.CIFailing},
		{"status context pending", []core.Check{
			{TypeName: "StatusContext", Context: "ci/lint", State: "PENDING"},
			{TypeName: "CheckRun", Name: "frontend", Status: "COMPLETED", Conclusion: "SUCCESS"},
		}, core.CIPending},
	}
	for _, tc := range cases {
		if got := core.CIFromChecks(tc.checks); got != tc.want {
			t.Errorf("%s: CIFromChecks = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCIFromChecksBlockedByOwner(t *testing.T) {
	vercelAuth := core.Check{
		TypeName: "StatusContext", Context: "Vercel", State: "FAILURE",
		TargetURL: "https://vercel.com/git/authorize?team=thesys-devs&slug=thesys-devs&teamId=team_VFrH0y6CmDLp2ZhQmgA485os&type=github",
	}
	vercelBuild := core.Check{
		TypeName: "StatusContext", Context: "Vercel", State: "FAILURE",
		TargetURL: "https://vercel.com/thesysdev/openui/3Hbz9abc",
	}
	cases := []struct {
		name   string
		checks []core.Check
		want   core.CIState
	}{
		// Real case: thesysdev/openui#1912 — the only red check is a team invite.
		{"vercel team authorization", []core.Check{vercelAuth}, core.CIBlocked},
		{"action required", []core.Check{
			{TypeName: "CheckRun", Name: "deploy", Status: "COMPLETED", Conclusion: "ACTION_REQUIRED"},
		}, core.CIBlocked},
		{"a real vercel build failure stays red", []core.Check{vercelBuild}, core.CIFailing},
		{"red wins over owner gate", []core.Check{
			{TypeName: "CheckRun", Name: "build", Status: "COMPLETED", Conclusion: "FAILURE"},
			{TypeName: "CheckRun", Name: "deploy", Status: "COMPLETED", Conclusion: "ACTION_REQUIRED"},
		}, core.CIFailing},
		{"owner gate wins over running", []core.Check{
			vercelAuth,
			{TypeName: "CheckRun", Name: "build", Status: "IN_PROGRESS"},
		}, core.CIBlocked},
	}
	for _, tc := range cases {
		if got := core.CIFromChecks(tc.checks); got != tc.want {
			t.Errorf("%s: CIFromChecks = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := core.CIBlocked.Label(); got != "blocked" {
		t.Errorf("blocked label = %q", got)
	}
}

// TestCIFromChecksDirtyEntries is the regression test for a rollup entry that
// has no name (or no conclusion, or no detailsUrl): the verdict must still be
// computed and nothing may panic.
func TestCIFromChecksDirtyEntries(t *testing.T) {
	cases := []struct {
		name   string
		checks []core.Check
		want   core.CIState
	}{
		{"nameless failure still counts", []core.Check{{Conclusion: "FAILURE"}}, core.CIFailing},
		{"nameless success", []core.Check{{Conclusion: "SUCCESS"}, {Name: "build", Conclusion: "SUCCESS"}}, core.CIGreen},
		{"nameless empty entry", []core.Check{{}}, core.CIPending},
		{"missing conclusion and detailsUrl", []core.Check{{TypeName: "CheckRun", Name: "x", Status: "COMPLETED"}}, core.CIPending},
		{"only context, no name", []core.Check{
			{TypeName: "StatusContext", Context: "ci/lint", State: "SUCCESS"},
		}, core.CIGreen},
	}
	for _, tc := range cases {
		if got := core.CIFromChecks(tc.checks); got != tc.want {
			t.Errorf("%s: CIFromChecks = %q, want %q", tc.name, got, tc.want)
		}
	}
	// A truly empty rollup is still "no CI" rather than "pending".
	if got := core.CIFromChecks(nil); got != core.CINone {
		t.Errorf("empty rollup = %q", got)
	}
	// Two nameless entries must not be merged into one group.
	got, err := core.CIFromRollup([]byte(`[{"conclusion":null},{"conclusion":"SUCCESS"},{"detailsUrl":"https://x"}]`))
	if err != nil || got != core.CIPending {
		t.Fatalf("dirty rollup = %q, %v (want pending)", got, err)
	}
}

func TestWaitingOf(t *testing.T) {
	mk := func(conflict core.ConflictState, ci core.CIState, review core.ReviewState) core.Row {
		return core.Row{Conflict: conflict, CI: ci, Review: review}
	}
	cases := []struct {
		name string
		row  core.Row
		want core.WaitingOn
	}{
		{"conflict needs us", mk(core.ConflictYes, core.CIGreen, core.ReviewNone), core.WaitAuthor},
		{"red ci needs us", mk(core.ConflictNo, core.CIFailing, core.ReviewNone), core.WaitAuthor},
		{"changes requested needs us", mk(core.ConflictNo, core.CIGreen, core.ReviewChanges), core.WaitAuthor},
		{"owner gate waits on maintainer", mk(core.ConflictNo, core.CIBlocked, core.ReviewNone), core.WaitMaintainer},
		{"running ci", mk(core.ConflictNo, core.CIPending, core.ReviewNone), core.WaitCI},
		{"review required", mk(core.ConflictNo, core.CIGreen, core.ReviewRequired), core.WaitMaintainer},
		{"approved and green", mk(core.ConflictNo, core.CIGreen, core.ReviewApproved), core.WaitNobody},
		{"no gate at all", mk(core.ConflictNo, core.CINone, core.ReviewNone), core.WaitNobody},
		{"lookup failed", core.Row{Conflict: core.ConflictUnknown, CI: core.CIUnknown}, core.WaitUnknown},
	}
	for _, tc := range cases {
		if got := core.WaitingOf(tc.row); got != tc.want {
			t.Errorf("%s: WaitingOf = %q, want %q", tc.name, got, tc.want)
		}
	}
	for _, want := range []struct {
		state core.WaitingOn
		label string
	}{
		{core.WaitAuthor, "you"},
		{core.WaitMaintainer, "maintainer"},
		{core.WaitCI, "ci"},
		{core.WaitNobody, "nobody"},
		{core.WaitUnknown, "?"},
	} {
		if got := want.state.Label(); got != want.label {
			t.Errorf("WaitingOn(%q).Label() = %q, want %q", want.state, got, want.label)
		}
	}
}
