package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// scriptedRunner answers every gh call with the same canned response and
// records the arguments, so a batch test can count requests.
type scriptedRunner struct {
	reply string
	err   error
	calls [][]string
}

func (r *scriptedRunner) Out(_ context.Context, args ...string) ([]byte, error) {
	r.calls = append(r.calls, args)
	if r.err != nil {
		return nil, r.err
	}
	return []byte(r.reply), nil
}

func activityRow(owner, repo string, number int) Row {
	return Row{Ref: Ref{Owner: owner, Repo: repo, Number: number}}
}

func TestActivityQueryAliasesAndGuards(t *testing.T) {
	rows := []Row{
		activityRow("acme", "widget", 7),
		activityRow("bad\"owner", "widget", 8), // would break the query: skipped
		activityRow("acme", "widget", 0),       // no number: skipped
		activityRow("acme", "gadget", 9),
	}
	q, idx := activityQuery(rows)
	if len(idx) != 2 {
		t.Fatalf("aliases = %v, want 2", idx)
	}
	if idx["p0"] != 0 || idx["p1"] != 3 {
		t.Fatalf("alias map = %v", idx)
	}
	if strings.Count(q, ":repository(") != 2 {
		t.Fatalf("query = %s", q)
	}
	for _, want := range []string{"owner:\"acme\"", "name:\"gadget\"", "pullRequest(number:9)", "comments(last:1)", "reviews(last:1)"} {
		if !strings.Contains(q, want) {
			t.Fatalf("query missing %q: %s", want, q)
		}
	}
}

func TestAttachActivityBatchesAndFillsFields(t *testing.T) {
	const n = 25 // two batches (20 + 5)
	rows := make([]Row, n)
	for i := range rows {
		rows[i] = activityRow("acme", "widget", i+1)
	}
	reply := `{"data":{"p0":{"pullRequest":{
		"comments":{"nodes":[{"author":{"login":"alice"},"createdAt":"2026-12-15T10:00:00Z"}]},
		"reviews":{"nodes":[{"author":{"login":"bob"},"submittedAt":"2026-12-16T10:00:00Z"}]}}}}}`
	gh := &scriptedRunner{reply: reply}

	attachActivity(context.Background(), gh, rows)

	if len(gh.calls) != 2 {
		t.Fatalf("activity requests = %d, want 2 for 25 rows", len(gh.calls))
	}
	for _, c := range gh.calls {
		if strings.Join(c[:3], " ") != "api graphql -f" {
			t.Fatalf("activity call = %v", c)
		}
	}
	// Only p0 is answered, so only the first PR of each batch is enriched.
	if rows[0].LastActor != "bob" || rows[0].LastEvent != "review" {
		t.Fatalf("row 0 activity = %+v", rows[0])
	}
	if rows[0].LastActivity == nil || !rows[0].LastActivity.Equal(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("row 0 timestamp = %v", rows[0].LastActivity)
	}
	// The review is newer than the comment, so it wins the pair.
	if rows[20].LastActor != "bob" {
		t.Fatalf("second batch row activity = %+v", rows[20])
	}
	if rows[1].LastActor != "" || rows[1].LastActivity != nil {
		t.Fatalf("unanswered rows must stay empty: %+v", rows[1])
	}
}

func TestAttachActivityFailureIsSilent(t *testing.T) {
	rows := []Row{activityRow("acme", "widget", 7)}
	gh := &scriptedRunner{err: fmt.Errorf("gh: network down")}
	attachActivity(context.Background(), gh, rows)
	if len(gh.calls) != 1 {
		t.Fatalf("calls = %d", len(gh.calls))
	}
	if rows[0].LastActor != "" || rows[0].LastActivity != nil {
		t.Fatalf("failed enrichment must leave the row alone: %+v", rows[0])
	}
	// Garbage also must not panic or half-fill rows.
	gh = &scriptedRunner{reply: `not json`}
	attachActivity(context.Background(), gh, rows)
	if rows[0].LastActor != "" {
		t.Fatalf("garbage reply = %+v", rows[0])
	}
}

func TestNewestActivity(t *testing.T) {
	var alias activityAlias
	raw := `{"pullRequest":{
		"comments":{"nodes":[]},
		"reviews":{"nodes":[{"author":{"login":"rev"},"submittedAt":"2026-12-16T10:00:00Z"}]}}}`
	if err := json.Unmarshal([]byte(raw), &alias); err != nil {
		t.Fatal(err)
	}
	if got := NewestActivity(&alias); got.Actor != "rev" || got.Event != "review" {
		t.Fatalf("NewestActivity = %+v", got)
	}
	if !NewestActivity(nil).Empty() {
		t.Fatal("nil alias must be empty")
	}
}

func TestFailedChecksExtraction(t *testing.T) {
	checks := []Check{
		{TypeName: "CheckRun", Name: "build", Status: "COMPLETED", Conclusion: "SUCCESS"},                                 // older run of build
		{TypeName: "CheckRun", Name: "build", Status: "COMPLETED", Conclusion: "FAILURE", DetailsURL: "https://ci/build"}, // newest: listed
		{TypeName: "CheckRun", Name: "lint", Status: "IN_PROGRESS"},                                                       // pending: not listed
		{TypeName: "CheckRun", Name: "deploy", Status: "COMPLETED", Conclusion: "ACTION_REQUIRED"},                        // owner gate: not listed
		{TypeName: "StatusContext", Context: "Vercel", State: "FAILURE", // third-party authorization
			TargetURL: "https://vercel.com/git/authorize?team=x"},
		{TypeName: "CheckRun", Status: "COMPLETED", Conclusion: "FAILURE"}, // nameless red: counted, not listed
	}
	got := failedCheckList(checks)
	if len(got) != 1 || got[0].Name != "build" || got[0].URL != "https://ci/build" {
		t.Fatalf("failed check list = %+v, want just build", got)
	}
	if CIFromChecks(checks) != CIFailing {
		t.Fatalf("CI = %q, want failing (the nameless red still counts)", CIFromChecks(checks))
	}
}

func TestCIBlockedIsNotFailed(t *testing.T) {
	checks := []Check{
		{TypeName: "StatusContext", Context: "Vercel", State: "FAILURE", TargetURL: "https://vercel.com/git/authorize?team=x"},
	}
	if got := CIFromChecks(checks); got != CIBlocked {
		t.Fatalf("CI = %q, want blocked", got)
	}
	if got := failedCheckList(checks); len(got) != 0 {
		t.Fatalf("owner-gated check listed as failed: %+v", got)
	}
}
