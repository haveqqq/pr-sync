package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/haveqqq/pr-sync/internal/core"
)

func searchJSON(prs ...[3]string) string {
	items := make([]string, len(prs))
	for i, p := range prs {
		items[i] = fmt.Sprintf(`{"number":%s,"title":%q,"url":"https://example/%s","updatedAt":%q,"repository":{"nameWithOwner":%q}}`,
			p[0], p[1], p[0], p[2], "acme/widget")
	}
	return "[" + strings.Join(items, ",") + "]"
}

func detailJSON(number int, mergeable, mergeState, review, updated string, checks string) string {
	return fmt.Sprintf(`{"number":%d,"title":"pr %d","url":"https://example/%d","updatedAt":%q,
		"baseRefName":"main","headRefName":"feat-%d","mergeable":%q,"mergeStateStatus":%q,
		"reviewDecision":%q,"statusCheckRollup":%s,
		"author":{"login":"me"},"headRepositoryOwner":{"login":"me"}}`,
		number, number, number, updated, number, mergeable, mergeState, review, checks)
}

func TestCollectSortsAndIsolatesFailures(t *testing.T) {
	gh := newFakeGH()
	gh.json["search prs"] = searchJSON(
		[3]string{"1", "clean on all counts", "2026-12-12T10:00:00Z"},
		[3]string{"2", "conflicting", "2026-12-12T09:00:00Z"},
		[3]string{"3", "ci red", "2026-12-12T08:00:00Z"},
		[3]string{"4", "gh says no", "2026-12-12T07:00:00Z"},
	)
	gh.handlers["pr view"] = func(args []string) ([]byte, error) {
		switch args[2] {
		case "1":
			return []byte(detailJSON(1, "MERGEABLE", "CLEAN", "APPROVED", "2026-12-12T10:00:00Z",
				`[{"__typename":"CheckRun","status":"COMPLETED","conclusion":"SUCCESS"}]`)), nil
		case "2":
			return []byte(detailJSON(2, "CONFLICTING", "DIRTY", "REVIEW_REQUIRED", "2026-12-12T09:00:00Z", `null`)), nil
		case "3":
			return []byte(detailJSON(3, "MERGEABLE", "CLEAN", "", "2026-12-12T08:00:00Z",
				`[{"__typename":"CheckRun","status":"COMPLETED","conclusion":"FAILURE"}]`)), nil
		}
		return nil, errors.New("HTTP 404: Not Found")
	}
	gh.handlers["repos/acme/widget/compare/main...me:feat-1"] = func([]string) ([]byte, error) {
		return []byte(`{"ahead_by":1,"behind_by":4}`), nil
	}
	gh.handlers["repos/acme/widget/compare/main...me:feat-2"] = func([]string) ([]byte, error) {
		return []byte(`{"ahead_by":2,"behind_by":0}`), nil
	}
	gh.handlers["repos/acme/widget/compare/main...me:feat-3"] = func([]string) ([]byte, error) {
		return nil, errors.New("compare unavailable")
	}

	coll, err := core.Collect(context.Background(), gh, core.CollectOptions{Limit: 4, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if len(coll.Rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(coll.Rows))
	}
	var order []string
	for _, r := range coll.Rows {
		order = append(order, fmt.Sprint(r.Number))
	}
	// 2 conflicts, 3 has failing CI, 1 is behind, 4 failed to load.
	if got := strings.Join(order, ","); got != "2,3,1,4" {
		t.Fatalf("order = %s, want 2,3,1,4", got)
	}

	byNum := map[int]core.Row{}
	for _, r := range coll.Rows {
		byNum[r.Number] = r
	}
	if r := byNum[1]; r.Behind != 4 || r.CI != core.CIGreen || r.Conflict != core.ConflictNo || r.Review != core.ReviewApproved {
		t.Fatalf("row 1 = %+v", r)
	}
	if r := byNum[2]; r.Conflict != core.ConflictYes || r.CI != core.CINone {
		t.Fatalf("row 2 = %+v", r)
	}
	if r := byNum[3]; r.CI != core.CIFailing {
		t.Fatalf("row 3 = %+v", r)
	}
	// The compare failure keeps the row but leaves "behind" unknown.
	if r := byNum[3]; r.Behind != -1 || !strings.Contains(r.Error, "compare unavailable") {
		t.Fatalf("row 3 should carry the compare error: %+v", r)
	}
	// The pr-view failure marks the row and does not kill the run.
	if r := byNum[4]; r.Conflict != core.ConflictUnknown || r.CI != core.CIUnknown || r.Error == "" {
		t.Fatalf("row 4 = %+v", r)
	}
	if len(coll.Errors) != 2 {
		t.Fatalf("errors = %+v, want 2 entries", coll.Errors)
	}

	// The limit is passed through to gh.
	args := strings.Join(gh.calls[0], " ")
	if !strings.Contains(args, "--limit 4") || !strings.Contains(args, "--author @me") {
		t.Fatalf("search args = %s", args)
	}

	// --json must stay machine readable.
	b, err := json.Marshal(coll)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		PRs []struct {
			Ref    string `json:"ref"`
			Behind int    `json:"behind"`
		} `json:"prs"`
		Errors []struct {
			Ref string `json:"ref"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.PRs) != 4 || decoded.PRs[0].Ref != "acme/widget#2" {
		t.Fatalf("json = %s", b)
	}
}

func TestCollectSearchFailureAborts(t *testing.T) {
	gh := newFakeGH()
	gh.errs["search prs"] = errors.New("gh: not logged in")
	if _, err := core.Collect(context.Background(), gh, core.CollectOptions{}); err == nil {
		t.Fatal("expected an error when the PR list fails")
	}
}

func TestCollectRowCarriesHeadBranchAndChecks(t *testing.T) {
	gh := newFakeGH()
	gh.json["search prs"] = searchJSON([3]string{"7", "checks detail", "2026-12-12T10:00:00Z"})
	gh.handlers["pr view"] = func(args []string) ([]byte, error) {
		return []byte(`{"number":7,"title":"checks detail","url":"https://example/7","updatedAt":"2026-12-12T10:00:00Z",
			"baseRefName":"main","headRefName":"feat/checks","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN",
			"reviewDecision":"APPROVED","statusCheckRollup":[
				{"__typename":"CheckRun","name":"build","status":"COMPLETED","conclusion":"SUCCESS","detailsUrl":"https://example/build"},
				{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://example/test"},
				{"__typename":"StatusContext","context":"ci/lint","state":"SUCCESS","targetUrl":"https://example/lint"}
			],
			"author":{"login":"me"},"headRepositoryOwner":{"login":"acme"}}`), nil
	}
	gh.handlers["repos/acme/widget/compare/main...feat/checks"] = func([]string) ([]byte, error) {
		return []byte(`{"ahead_by":2,"behind_by":1}`), nil
	}

	coll, err := core.Collect(context.Background(), gh, core.CollectOptions{Limit: 1, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if len(coll.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(coll.Rows))
	}
	r := coll.Rows[0]
	if r.HeadBranch != "feat/checks" {
		t.Fatalf("HeadBranch = %q, want feat/checks", r.HeadBranch)
	}
	if len(r.Checks) != 3 {
		t.Fatalf("Checks = %d, want 3", len(r.Checks))
	}
	if r.Checks[0].Name != "build" || r.Checks[0].DetailsURL != "https://example/build" {
		t.Fatalf("check 0 = %+v", r.Checks[0])
	}
	if r.Checks[1].Name != "test" || r.Checks[1].Conclusion != "FAILURE" {
		t.Fatalf("check 1 = %+v", r.Checks[1])
	}
	if r.Checks[2].Context != "ci/lint" || r.Checks[2].TargetURL != "https://example/lint" {
		t.Fatalf("check 2 = %+v", r.Checks[2])
	}
	if r.CI != core.CIFailing {
		t.Fatalf("CI = %q, want failing", r.CI)
	}

	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		HeadBranch string `json:"head_branch"`
		Checks     []struct {
			Name    string `json:"name"`
			Context string `json:"context"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.HeadBranch != "feat/checks" {
		t.Fatalf("json head_branch = %q (%s)", decoded.HeadBranch, b)
	}
	if len(decoded.Checks) != 3 || decoded.Checks[0].Name != "build" || decoded.Checks[2].Context != "ci/lint" {
		t.Fatalf("json checks = %+v (%s)", decoded.Checks, b)
	}
}

func TestCollectEmpty(t *testing.T) {
	gh := newFakeGH()
	gh.json["search prs"] = `[]`
	coll, err := core.Collect(context.Background(), gh, core.CollectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(coll.Rows) != 0 || len(coll.Errors) != 0 {
		t.Fatalf("collection = %+v", coll)
	}
}

// TestCollectActivityWaitingAndFailedChecks covers the enrichment: the newest
// run per check name wins, the panel's failed-check list and the waiting-on
// field are filled, and the activity query is one batched request.
func TestCollectActivityWaitingAndFailedChecks(t *testing.T) {
	gh := newFakeGH()
	gh.json["search prs"] = searchJSON([3]string{"1", "newest run wins", "2026-12-17T02:53:25Z"})
	gh.handlers["pr view"] = func([]string) ([]byte, error) {
		return []byte(`{"number":1,"title":"newest run wins","url":"https://example/1","updatedAt":"2026-12-17T02:53:25Z",
			"baseRefName":"main","headRefName":"feat-1","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN",
			"reviewDecision":"REVIEW_REQUIRED","statusCheckRollup":[
				{"__typename":"CheckRun","name":"frontend-invariants","status":"COMPLETED","conclusion":"CANCELLED","completedAt":"2026-12-17T02:52:43Z"},
				{"__typename":"CheckRun","name":"frontend-invariants","status":"COMPLETED","conclusion":"SUCCESS","completedAt":"2026-12-17T02:53:25Z"},
				{"__typename":"CheckRun","status":"COMPLETED","conclusion":"FAILURE"},
				{"__typename":"CheckRun","name":"deploy","status":"COMPLETED","conclusion":"ACTION_REQUIRED"}
			],
			"author":{"login":"me"},"headRepositoryOwner":{"login":"acme"}}`), nil
	}
	gh.handlers["repos/acme/widget/compare/main...feat-1"] = func([]string) ([]byte, error) {
		return []byte(`{"ahead_by":2,"behind_by":0}`), nil
	}
	gh.handlers["graphql"] = func(args []string) ([]byte, error) {
		if !strings.Contains(args[len(args)-1], "pullRequest(number:1)") {
			t.Errorf("activity query = %v", args)
		}
		return []byte(`{"data":{"p0":{"pullRequest":{
			"comments":{"nodes":[{"author":{"login":"alice"},"createdAt":"2026-12-17T01:00:00Z"}]},
			"reviews":{"nodes":[]}}}}}`), nil
	}

	coll, err := core.Collect(context.Background(), gh, core.CollectOptions{Limit: 1, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if len(coll.Errors) != 0 {
		t.Fatalf("errors = %+v, want none (activity is enrichment)", coll.Errors)
	}
	r := coll.Rows[0]
	// The superseded cancelled run must not make it red; the nameless failure does.
	if r.CI != core.CIFailing {
		t.Fatalf("CI = %q, want failing (nameless FAILURE)", r.CI)
	}
	// Only named red checks are listed; the nameless one cannot be named.
	if len(r.FailedChecks) != 0 {
		t.Fatalf("FailedChecks = %+v, want none listed", r.FailedChecks)
	}
	if r.Review != core.ReviewRequired || r.WaitingOn != core.WaitAuthor {
		t.Fatalf("review=%q waiting=%q", r.Review, r.WaitingOn)
	}
	if r.Risk != core.RiskCIFailing.String() {
		t.Fatalf("Risk = %q", r.Risk)
	}
	if r.LastActor != "alice" || r.LastEvent != "comment" || r.LastActivity == nil {
		t.Fatalf("activity = %+v", r)
	}

	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		CI             string `json:"ci"`
		Risk           string `json:"risk"`
		WaitingOn      string `json:"waiting_on"`
		LastActor      string `json:"last_actor"`
		LastEvent      string `json:"last_event"`
		LastActivityAt string `json:"last_activity_at"`
		FailedChecks   []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"failed_checks"`
	}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.WaitingOn != "author" || decoded.Risk != "ci-failing" || decoded.LastActor != "alice" {
		t.Fatalf("json = %s", b)
	}
	if decoded.LastActivityAt == "" {
		t.Fatalf("last_activity_at missing: %s", b)
	}
}

func TestCollectListsNamedFailedChecks(t *testing.T) {
	gh := newFakeGH()
	gh.json["search prs"] = searchJSON([3]string{"1", "three red", "2026-12-17T02:53:25Z"})
	gh.handlers["pr view"] = func([]string) ([]byte, error) {
		return []byte(`{"number":1,"title":"three red","url":"https://example/1","updatedAt":"2026-12-17T02:53:25Z",
			"baseRefName":"main","headRefName":"feat-1","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN",
			"reviewDecision":"","statusCheckRollup":[
				{"__typename":"CheckRun","name":"build","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://ci/build"},
				{"__typename":"CheckRun","name":"test (1/4)","status":"IN_PROGRESS"},
				{"__typename":"StatusContext","context":"Vercel","state":"FAILURE","targetUrl":"https://vercel.com/git/authorize?team=x"},
				{"__typename":"CheckRun","name":"deploy","status":"COMPLETED","conclusion":"ACTION_REQUIRED"}
			],
			"author":{"login":"me"},"headRepositoryOwner":{"login":"acme"}}`), nil
	}
	gh.handlers["repos/acme/widget/compare/main...feat-1"] = func([]string) ([]byte, error) {
		return []byte(`{"ahead_by":2,"behind_by":3}`), nil
	}

	coll, err := core.Collect(context.Background(), gh, core.CollectOptions{Limit: 1, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	r := coll.Rows[0]
	if r.CI != core.CIFailing {
		t.Fatalf("CI = %q", r.CI)
	}
	if len(r.FailedChecks) != 1 || r.FailedChecks[0].Name != "build" || r.FailedChecks[0].URL != "https://ci/build" {
		t.Fatalf("FailedChecks = %+v, want build with its link", r.FailedChecks)
	}
	if r.WaitingOn != core.WaitAuthor {
		t.Fatalf("waiting = %q", r.WaitingOn)
	}
}
