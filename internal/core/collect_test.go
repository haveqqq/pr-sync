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
