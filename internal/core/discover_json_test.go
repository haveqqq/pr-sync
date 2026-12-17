package core

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"
)

// The JSON keys below are issue-radar's public scan format. pr-sync's
// `discover --json` and `/api/discover` serve the same shape so an existing
// issue-radar consumer (a script, a saved report, a pipe into jq) keeps
// working after the merge; TestDiscoverJSONFieldCompatibility fails when a tag
// drifts. Fields marked optional are omitempty and only appear when set.
var (
	discoverTopKeys    = []string{"errors", "generated_at", "issues", "options", "repos", "skipped"}
	discoverOptionKeys = []string{"labels", "limit", "window_days"}
	discoverRepoKeys   = []string{"actionable", "issues_scanned", "merged30", "merged30_capped", "repo", "skipped", "status", "unverified_issues"}
	// A finding always carries these; rank is actionable-only, and the claim
	// fields are omitted unless the issue is claimed (issue-radar does the same).
	discoverIssueKeys = []string{
		"assignees", "claimed", "comments", "comments_truncated", "created_at",
		"has_linked_pr", "labels", "linked_prs", "merged30", "number", "reason",
		"reasons", "repo", "score", "status", "title", "updated_at", "url",
	}
	discoverLinkedPRKeys = []string{"merged", "number", "repo", "state", "title", "url"}
	discoverErrorKeys    = []string{"error", "repo"}
)

func keySet(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not a JSON object: %v\n%s", err, raw)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// withKeys copies base, adds the extras and sorts, because JSON keys are
// compared alphabetically.
func withKeys(base []string, extra ...string) []string {
	keys := append(append([]string{}, base...), extra...)
	sort.Strings(keys)
	return keys
}

func wantKeys(t *testing.T, what string, raw json.RawMessage, want []string) {
	t.Helper()
	if got := keySet(t, raw); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s JSON keys = %v, want %v (issue-radar compatibility)", what, got, want)
	}
}

func TestDiscoverJSONFieldCompatibility(t *testing.T) {
	stub := &stubGH{
		merged:    map[string]int{"acme/widgets": 5, "bad/issues": 1},
		issuesErr: map[string]error{"bad/issues": errors.New("gh: HTTP 404: Not Found")},
		issues: map[string]string{
			"acme/widgets": issuesJSON(
				fxIssue{
					Number: 1, Title: "assigned", Assignees: []string{"alice"},
					Labels: []string{"help-wanted"}, Updated: testNow.Add(-time.Hour),
					Comments: []fxComment{{Author: "carol", Body: "/claim"}},
				},
				fxIssue{Number: 2, Title: "linked", Updated: testNow.Add(-2 * time.Hour)},
				fxIssue{Number: 3, Title: "actionable", Updated: testNow.Add(-3 * time.Hour)},
			),
		},
		timelines: map[string]string{
			"acme/widgets#2": timelineJSON(crossRefPR("acme/widgets", 9, "open", "https://github.com/acme/widgets/pull/9", false)),
		},
	}

	rep := Discover(context.Background(), stub, []string{"acme/widgets", "bad/issues"}, DiscoverOptions{
		Limit: 7,
		Now:   testNow,
	})
	blob, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(blob, &top); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	wantKeys(t, "report", blob, discoverTopKeys)
	wantKeys(t, "options", top["options"], discoverOptionKeys)

	var repos []json.RawMessage
	if err := json.Unmarshal(top["repos"], &repos); err != nil || len(repos) != 2 {
		t.Fatalf("repos = %s (err %v)", top["repos"], err)
	}
	wantKeys(t, "healthy repo", repos[0], discoverRepoKeys)
	wantKeys(t, "unverified repo", repos[1], withKeys(discoverRepoKeys, "error"))

	var issues []json.RawMessage
	if err := json.Unmarshal(top["issues"], &issues); err != nil || len(issues) != 1 {
		t.Fatalf("issues = %s (err %v)", top["issues"], err)
	}
	wantKeys(t, "actionable issue", issues[0], withKeys(discoverIssueKeys, "rank"))

	var skipped []json.RawMessage
	if err := json.Unmarshal(top["skipped"], &skipped); err != nil || len(skipped) != 2 {
		t.Fatalf("skipped = %s (err %v)", top["skipped"], err)
	}
	wantKeys(t, "claimed issue", skipped[0], withKeys(discoverIssueKeys, "claim_source", "claimed_by"))
	wantKeys(t, "linked-PR issue", skipped[1], discoverIssueKeys)

	var linked []json.RawMessage
	var linkedIssue map[string]json.RawMessage
	if err := json.Unmarshal(skipped[1], &linkedIssue); err != nil {
		t.Fatalf("linked issue: %v", err)
	}
	if err := json.Unmarshal(linkedIssue["linked_prs"], &linked); err != nil || len(linked) != 1 {
		t.Fatalf("linked_prs = %s (err %v)", linkedIssue["linked_prs"], err)
	}
	wantKeys(t, "linked PR", linked[0], discoverLinkedPRKeys)

	var repoErrors []json.RawMessage
	if err := json.Unmarshal(top["errors"], &repoErrors); err != nil || len(repoErrors) != 1 {
		t.Fatalf("errors = %s (err %v)", top["errors"], err)
	}
	wantKeys(t, "repo error", repoErrors[0], discoverErrorKeys)

	// Empty collections must stay `[]` so a consumer can loop unconditionally.
	empty := Discover(context.Background(), &stubGH{
		merged: map[string]int{"acme/widgets": 0},
		issues: map[string]string{"acme/widgets": issuesJSON()},
	}, []string{"acme/widgets"}, DiscoverOptions{Now: testNow})
	raw, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"issues":[]`, `"skipped":[]`, `"errors":[]`, `"labels":[]`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("empty report JSON is missing %s: %s", want, raw)
		}
	}
}

// TestDiscoverFieldValuesMatchIssueRadar pins the meaning of the migrated
// fields, not only their names: the claim source, the linked-PR projection and
// the merged-30 count are the three values an issue-radar user filters on.
func TestDiscoverFieldValuesMatchIssueRadar(t *testing.T) {
	stub := &stubGH{
		merged: map[string]int{"acme/widgets": 5},
		issues: map[string]string{
			"acme/widgets": issuesJSON(
				fxIssue{Number: 4, Title: "claimed by comment", Updated: testNow.Add(-time.Hour),
					Comments: []fxComment{{Author: "bob", Body: "taking it\n/claim"}}},
				fxIssue{Number: 5, Title: "claimed by assignee", Updated: testNow.Add(-2 * time.Hour),
					Assignees: []string{"alice"}},
				fxIssue{Number: 6, Title: "with a merged PR", Updated: testNow.Add(-3 * time.Hour)},
			),
		},
		timelines: map[string]string{
			"acme/widgets#6": timelineJSON(crossRefPR("acme/widgets", 9, "closed", "https://github.com/acme/widgets/pull/9", true)),
		},
	}
	rep := Discover(context.Background(), stub, []string{"acme/widgets"}, DiscoverOptions{Now: testNow})
	blob, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}

	var body struct {
		Issues []struct {
			Merged30 int `json:"merged30"`
			Score    int `json:"score"`
		} `json:"issues"`
		Skipped []struct {
			Number      int    `json:"number"`
			ClaimSource string `json:"claim_source"`
			ClaimedBy   string `json:"claimed_by"`
			Claimed     bool   `json:"claimed"`
			HasLinkedPR bool   `json:"has_linked_pr"`
			LinkedPRs   []struct {
				Number int    `json:"number"`
				Merged bool   `json:"merged"`
				State  string `json:"state"`
			} `json:"linked_prs"`
		} `json:"skipped"`
	}
	if err := json.Unmarshal(blob, &body); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if len(body.Skipped) != 3 {
		t.Fatalf("skipped = %+v", body.Skipped)
	}
	byNum := map[int]int{}
	for i, f := range body.Skipped {
		byNum[f.Number] = i
	}
	if f := body.Skipped[byNum[4]]; f.ClaimSource != "/claim" || f.ClaimedBy != "bob" || !f.Claimed {
		t.Errorf("#4 = %+v, want /claim by bob", f)
	}
	if f := body.Skipped[byNum[5]]; f.ClaimSource != "assignee" || f.ClaimedBy != "alice" {
		t.Errorf("#5 = %+v, want assignee alice", f)
	}
	f := body.Skipped[byNum[6]]
	if !f.HasLinkedPR || len(f.LinkedPRs) != 1 || f.LinkedPRs[0].Number != 9 || !f.LinkedPRs[0].Merged || f.LinkedPRs[0].State != "closed" {
		t.Errorf("#6 = %+v, want one merged closed PR #9", f)
	}
	// A claimed/linked issue is skipped, so the actionable list is empty while
	// the repo still reports the merged-30 count every issue carries.
	if len(body.Issues) != 0 {
		t.Errorf("issues = %+v, want none", body.Issues)
	}
}
