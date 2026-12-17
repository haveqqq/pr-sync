package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

// ---------- fixtures ----------

type fxComment struct{ Author, Body string }

type fxIssue struct {
	Number    int
	Title     string
	Labels    []string
	Assignees []string
	Created   time.Time
	Updated   time.Time
	Comments  []fxComment
}

// issuesJSON renders the subset of `gh issue list --json` output we consume.
func issuesJSON(issues ...fxIssue) string {
	type label struct {
		Name string `json:"name"`
	}
	type assignee struct {
		Login string `json:"login"`
	}
	type comment struct {
		Author struct {
			Login string `json:"login"`
		} `json:"author"`
		Body string `json:"body"`
	}
	type issue struct {
		Number    int        `json:"number"`
		Title     string     `json:"title"`
		URL       string     `json:"url"`
		CreatedAt time.Time  `json:"createdAt"`
		UpdatedAt time.Time  `json:"updatedAt"`
		Labels    []label    `json:"labels"`
		Assignees []assignee `json:"assignees"`
		Comments  []comment  `json:"comments"`
	}
	out := make([]issue, 0, len(issues))
	for _, in := range issues {
		created := in.Created
		if created.IsZero() {
			created = in.Updated.Add(-24 * time.Hour)
		}
		it := issue{
			Number:    in.Number,
			Title:     in.Title,
			URL:       fmt.Sprintf("https://github.com/acme/widgets/issues/%d", in.Number),
			CreatedAt: created,
			UpdatedAt: in.Updated,
			Labels:    []label{},
			Assignees: []assignee{},
			Comments:  []comment{},
		}
		for _, l := range in.Labels {
			it.Labels = append(it.Labels, label{Name: l})
		}
		for _, a := range in.Assignees {
			it.Assignees = append(it.Assignees, assignee{Login: a})
		}
		for _, c := range in.Comments {
			cm := comment{Body: c.Body}
			cm.Author.Login = c.Author
			it.Comments = append(it.Comments, cm)
		}
		out = append(out, it)
	}
	b, err := json.Marshal(out)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func timelineJSON(events ...any) string {
	b, err := json.Marshal(events)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// crossRefPR builds a timeline cross-referenced event pointing at a pull request.
func crossRefPR(repo string, num int, state, url string, merged bool) map[string]any {
	pr := map[string]any{"url": url, "html_url": url, "merged_at": nil}
	if merged {
		pr["merged_at"] = "2026-12-01T00:00:00Z"
	}
	return map[string]any{
		"event": "cross-referenced",
		"source": map[string]any{"issue": map[string]any{
			"number":       num,
			"title":        fmt.Sprintf("PR %d", num),
			"state":        state,
			"html_url":     url,
			"repository":   map[string]any{"full_name": repo},
			"pull_request": pr,
		}},
	}
}

// crossRefIssue builds a timeline cross-referenced event pointing at a plain issue.
func crossRefIssue(repo string, num int) map[string]any {
	return map[string]any{
		"event": "cross-referenced",
		"source": map[string]any{"issue": map[string]any{
			"number":       num,
			"title":        fmt.Sprintf("issue %d", num),
			"state":        "open",
			"html_url":     fmt.Sprintf("https://github.com/%s/issues/%d", repo, num),
			"pull_request": nil,
		}},
	}
}

// ---------- fake gh ----------

type stubGH struct {
	merged      map[string]int
	mergedErr   map[string]error
	issues      map[string]string // key: repo or "repo|label"
	issuesErr   map[string]error
	timelines   map[string]string // key: "repo#number"
	timelineErr map[string]error

	mu    sync.Mutex
	calls []string
}

func (s *stubGH) Out(_ context.Context, args ...string) ([]byte, error) {
	s.mu.Lock()
	s.calls = append(s.calls, strings.Join(args, " "))
	s.mu.Unlock()

	switch {
	case len(args) >= 2 && args[0] == "issue" && args[1] == "list":
		repo, label := argValue(args, "--repo"), argValue(args, "--label")
		key := repo
		if label != "" {
			key = repo + "|" + label
		}
		if err := s.issuesErr[key]; err != nil {
			return nil, err
		}
		if err := s.issuesErr[repo]; err != nil {
			return nil, err
		}
		out, ok := s.issues[key]
		if !ok {
			return nil, fmt.Errorf("stub: no issue list fixture for %q", key)
		}
		return []byte(out), nil

	case containsArg(args, "search/issues"):
		repo := repoFromSearchQuery(argPrefix(args, "q="))
		if err := s.mergedErr[repo]; err != nil {
			return nil, err
		}
		n, ok := s.merged[repo]
		if !ok {
			return nil, fmt.Errorf("stub: no merged30 fixture for %q", repo)
		}
		return []byte(fmt.Sprintf(`{"total_count":%d,"incomplete_results":false,"items":[]}`, n)), nil

	case len(args) >= 2 && args[0] == "api":
		slug, num, ok := parseTimelinePath(args[1])
		if !ok {
			return nil, fmt.Errorf("stub: unexpected api path %q", args[1])
		}
		key := fmt.Sprintf("%s#%d", slug, num)
		if err := s.timelineErr[key]; err != nil {
			return nil, err
		}
		out, ok := s.timelines[key]
		if !ok {
			return []byte("[]"), nil
		}
		return []byte(out), nil
	}
	return nil, fmt.Errorf("stub: unexpected gh call %v", args)
}

func (s *stubGH) recordedCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func argValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func argPrefix(args []string, prefix string) string {
	for _, a := range args {
		if strings.HasPrefix(a, prefix) {
			return strings.TrimPrefix(a, prefix)
		}
	}
	return ""
}

func containsArg(args []string, sub string) bool {
	for _, a := range args {
		if strings.Contains(a, sub) {
			return true
		}
	}
	return false
}

func repoFromSearchQuery(q string) string {
	for _, f := range strings.Fields(q) {
		if strings.HasPrefix(f, "repo:") {
			return strings.TrimPrefix(f, "repo:")
		}
	}
	return ""
}

// parseTimelinePath parses "repos/<owner>/<repo>/issues/<n>/timeline?per_page=100".
func parseTimelinePath(path string) (slug string, num int, ok bool) {
	path, _, _ = strings.Cut(path, "?")
	parts := strings.Split(path, "/")
	if len(parts) != 6 || parts[0] != "repos" || parts[3] != "issues" || parts[5] != "timeline" {
		return "", 0, false
	}
	if _, err := fmt.Sscanf(parts[4], "%d", &num); err != nil {
		return "", 0, false
	}
	return parts[1] + "/" + parts[2], num, true
}

// ---------- tests ----------

func TestHasClaim(t *testing.T) {
	cases := []struct {
		body string
		want bool
	}{
		{"/claim", true},
		{"I'd like to /claim this issue", true},
		{"@maintainer /Claim please", true},
		{"`/claim`", true},
		{"/claim.", true},
		{"line one\n/claim\nline two", true},
		{"https://github.com/acme/widgets/issues/1#issuecomment /claim", true},
		{"/claimed", false},
		{"/claiming", false},
		{"see https://example.com/claim", false},
		{"no claim here", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := HasClaim(tc.body); got != tc.want {
			t.Errorf("HasClaim(%q) = %v, want %v", tc.body, got, tc.want)
		}
	}
}

func TestDiscoverFiltersAndSorts(t *testing.T) {
	stub := &stubGH{
		merged: map[string]int{"acme/widgets": 5, "acme/gadgets": 12},
		issues: map[string]string{
			"acme/widgets": issuesJSON(
				fxIssue{
					Number: 1, Title: "already assigned", Assignees: []string{"alice"},
					Updated:  testNow.Add(-1 * time.Hour),
					Comments: []fxComment{{Author: "carol", Body: "/claim"}},
				},
				fxIssue{
					Number: 2, Title: "claimed in comment", Updated: testNow.Add(-2 * time.Hour),
					Comments: []fxComment{{Author: "bob", Body: "I'll take this\n/claim"}},
				},
				fxIssue{Number: 3, Title: "has linked pr", Updated: testNow.Add(-3 * time.Hour)},
				fxIssue{Number: 4, Title: "older actionable", Labels: []string{"help-wanted"}, Updated: testNow.Add(-48 * time.Hour)},
				fxIssue{Number: 5, Title: "newer actionable", Labels: []string{"good-first-issue"}, Updated: testNow.Add(-2 * time.Hour)},
			),
			"acme/gadgets": issuesJSON(
				fxIssue{Number: 10, Title: "gadget issue", Updated: testNow.Add(-72 * time.Hour)},
			),
		},
		timelines: map[string]string{
			"acme/widgets#3": timelineJSON(
				map[string]any{"event": "commented"},
				crossRefPR("acme/widgets", 30, "open", "https://github.com/acme/widgets/pull/30", false),
				crossRefPR("acme/widgets", 31, "closed", "https://github.com/acme/widgets/pull/31", true),
			),
			"acme/widgets#4": timelineJSON(
				map[string]any{"event": "commented"},
				crossRefIssue("acme/widgets", 40),
			),
		},
	}

	rep := Discover(context.Background(), stub, []string{"acme/widgets", "acme/gadgets"}, DiscoverOptions{Now: testNow})

	// Actionable: sorted by merged30 desc, then updated desc.
	if len(rep.Issues) != 3 {
		t.Fatalf("got %d actionable issues, want 3: %+v", len(rep.Issues), rep.Issues)
	}
	wantOrder := []struct {
		repo   string
		number int
		merged int
	}{
		{"acme/gadgets", 10, 12},
		{"acme/widgets", 5, 5},
		{"acme/widgets", 4, 5},
	}
	for i, want := range wantOrder {
		got := rep.Issues[i]
		if got.Repo != want.repo || got.Number != want.number {
			t.Errorf("issues[%d] = %s#%d, want %s#%d", i, got.Repo, got.Number, want.repo, want.number)
		}
		if got.Rank != i+1 {
			t.Errorf("issues[%d].Rank = %d, want %d", i, got.Rank, i+1)
		}
		if got.Merged30 != want.merged || got.Score != want.merged {
			t.Errorf("issues[%d] merged30/score = %d/%d, want %d", i, got.Merged30, got.Score, want.merged)
		}
		if got.Status != "ok" || got.Claimed || got.HasLinkedPR || got.Error != "" {
			t.Errorf("issues[%d] unexpected flags: %+v", i, got)
		}
		if len(got.Reasons) == 0 || got.Reason == "" {
			t.Errorf("issues[%d] has no reason: %+v", i, got)
		}
	}
	if r := rep.Issues[0].Reason; !strings.Contains(r, "unclaimed") || !strings.Contains(r, "no linked PR") ||
		!strings.Contains(r, "12 merged PRs in 30d") || !strings.Contains(r, "updated 3d ago") {
		t.Errorf("gadgets#10 reason = %q", r)
	}
	if r := rep.Issues[1].Reason; !strings.Contains(r, "5 merged PRs in 30d") || !strings.Contains(r, "updated 2h ago") {
		t.Errorf("widgets#5 reason = %q", r)
	}
	if r := rep.Issues[2].Reason; !strings.Contains(r, "5 merged PRs in 30d") || !strings.Contains(r, "updated 2d ago") {
		t.Errorf("widgets#4 reason = %q", r)
	}
	if labels := rep.Issues[1].Labels; len(labels) != 1 || labels[0] != "good-first-issue" {
		t.Errorf("widgets#5 labels = %v", labels)
	}

	// Skipped: 1 (assignee), 2 (/claim), 3 (linked PRs).
	if len(rep.Skipped) != 3 {
		t.Fatalf("got %d skipped issues, want 3: %+v", len(rep.Skipped), rep.Skipped)
	}
	byNum := map[int]Finding{}
	for _, f := range rep.Skipped {
		byNum[f.Number] = f
		if f.Rank != 0 {
			t.Errorf("skipped %s#%d has rank %d", f.Repo, f.Number, f.Rank)
		}
		if f.Reason == "" || len(f.Reasons) == 0 {
			t.Errorf("skipped %s#%d has no reason", f.Repo, f.Number)
		}
	}
	if f := byNum[1]; !f.Claimed || f.ClaimSource != "assignee" || f.ClaimedBy != "alice" {
		t.Errorf("assigned issue = %+v, want claimed by assignee alice", f)
	}
	if f := byNum[2]; !f.Claimed || f.ClaimSource != "/claim" || f.ClaimedBy != "bob" {
		t.Errorf("/claim issue = %+v, want claimed via /claim by bob", f)
	}
	if f := byNum[3]; f.Claimed || !f.HasLinkedPR || len(f.LinkedPRs) != 2 {
		t.Fatalf("linked issue = %+v, want 2 linked PRs", f)
	} else {
		if p := f.LinkedPRs[0]; p.Number != 30 || p.Repo != "acme/widgets" || p.State != "open" || p.Merged || p.URL != "https://github.com/acme/widgets/pull/30" || p.Title != "PR 30" {
			t.Errorf("linked PR[0] = %+v", p)
		}
		if p := f.LinkedPRs[1]; p.Number != 31 || !p.Merged || p.State != "closed" {
			t.Errorf("linked PR[1] = %+v", p)
		}
		if !strings.Contains(f.Reason, "has linked PR") || !strings.Contains(f.Reason, "acme/widgets#30") {
			t.Errorf("linked issue reason = %q", f.Reason)
		}
	}
	// Plain-issue cross-reference must not count as a linked PR.
	if f := rep.Issues[2]; f.Number != 4 || f.HasLinkedPR || len(f.LinkedPRs) != 0 {
		t.Errorf("widgets#4 should have no linked PR: %+v", f)
	}

	// Repo summaries keep input order.
	if len(rep.Repos) != 2 {
		t.Fatalf("got %d repo results, want 2", len(rep.Repos))
	}
	w := rep.Repos[0]
	if w.Repo != "acme/widgets" || w.Status != "ok" || w.Merged30 != 5 || w.Merged30Capped ||
		w.IssuesScanned != 5 || w.Actionable != 2 || w.Skipped != 3 || w.Unverified != 0 || w.Error != "" {
		t.Errorf("widgets repo result = %+v", w)
	}
	g := rep.Repos[1]
	if g.Repo != "acme/gadgets" || g.Status != "ok" || g.Merged30 != 12 || g.IssuesScanned != 1 || g.Actionable != 1 {
		t.Errorf("gadgets repo result = %+v", g)
	}
	if len(rep.Errors) != 0 {
		t.Errorf("unexpected errors: %+v", rep.Errors)
	}

	// The search query and timeline paths are what the README documents.
	calls := stub.recordedCalls()
	wantSearch := "api -X GET search/issues -f q=repo:acme/widgets is:pr is:merged merged:>=2026-11-16 -f per_page=1"
	if !containsCall(calls, wantSearch) {
		t.Errorf("missing search call %q in:\n%s", wantSearch, strings.Join(calls, "\n"))
	}
	if !containsCall(calls, "api repos/acme/widgets/issues/4/timeline?per_page=100") {
		t.Errorf("missing timeline call for widgets#4 in:\n%s", strings.Join(calls, "\n"))
	}
	if !containsCall(calls, "issue list --repo acme/widgets --state open --limit 30 --search sort:updated-desc --json "+issueListFields) {
		t.Errorf("missing issue list call in:\n%s", strings.Join(calls, "\n"))
	}
}

func containsCall(calls []string, want string) bool {
	for _, c := range calls {
		if c == want {
			return true
		}
	}
	return false
}

func TestDiscoverLabelQueriesMergeAndCap(t *testing.T) {
	stub := &stubGH{
		merged: map[string]int{"acme/widgets": 3},
		issues: map[string]string{
			"acme/widgets|good-first-issue": issuesJSON(
				fxIssue{Number: 2, Title: "gfi two", Updated: testNow.Add(-30 * time.Minute)},
				fxIssue{Number: 1, Title: "gfi one", Updated: testNow.Add(-1 * time.Hour)},
			),
			"acme/widgets|help-wanted": issuesJSON(
				fxIssue{Number: 3, Title: "hw three", Updated: testNow.Add(-3 * time.Hour)},
				fxIssue{Number: 2, Title: "gfi two", Updated: testNow.Add(-30 * time.Minute)},
			),
		},
	}

	rep := Discover(context.Background(), stub, []string{"acme/widgets"}, DiscoverOptions{
		Labels: []string{"good-first-issue", "help-wanted"},
		Limit:  2,
		Now:    testNow,
	})

	// Merged by number, sorted by updated desc, then capped at limit: 2 (-30m), 1 (-1h).
	if len(rep.Issues) != 2 {
		t.Fatalf("got %d actionable issues, want 2: %+v", len(rep.Issues), rep.Issues)
	}
	if rep.Issues[0].Number != 2 || rep.Issues[1].Number != 1 {
		t.Errorf("issues = %d, %d; want 2, 1", rep.Issues[0].Number, rep.Issues[1].Number)
	}
	if rep.Repos[0].IssuesScanned != 2 {
		t.Errorf("issues scanned = %d, want 2", rep.Repos[0].IssuesScanned)
	}
	if got := rep.Options.Labels; len(got) != 2 || got[0] != "good-first-issue" || got[1] != "help-wanted" {
		t.Errorf("report options labels = %v", got)
	}

	calls := stub.recordedCalls()
	for _, label := range []string{"good-first-issue", "help-wanted"} {
		want := "issue list --repo acme/widgets --state open --limit 2 --search sort:updated-desc --json " + issueListFields + " --label " + label
		if !containsCall(calls, want) {
			t.Errorf("missing label call %q in:\n%s", want, strings.Join(calls, "\n"))
		}
	}
	// Deduplicated issue #2 is inspected once (one timeline request).
	timelineCalls := 0
	for _, c := range calls {
		if strings.Contains(c, "issues/2/timeline") {
			timelineCalls++
		}
	}
	if timelineCalls != 1 {
		t.Errorf("timeline calls for issue 2 = %d, want 1", timelineCalls)
	}
}

func TestDiscoverRepoFailureIsUnverified(t *testing.T) {
	stub := &stubGH{
		merged:    map[string]int{"acme/widgets": 4, "bad/issues": 1},
		mergedErr: map[string]error{"bad/search": errors.New("gh: search API rate limit exceeded")},
		issuesErr: map[string]error{"bad/issues": errors.New("gh: HTTP 404: Not Found")},
		issues: map[string]string{
			"acme/widgets": issuesJSON(
				fxIssue{Number: 7, Title: "still works", Updated: testNow.Add(-2 * time.Hour)},
			),
		},
	}

	rep := Discover(context.Background(), stub, []string{"bad/issues", "acme/widgets", "bad/search"}, DiscoverOptions{Now: testNow})

	if len(rep.Issues) != 1 || rep.Issues[0].Repo != "acme/widgets" || rep.Issues[0].Number != 7 {
		t.Fatalf("actionable issues = %+v, want only acme/widgets#7", rep.Issues)
	}
	if len(rep.Repos) != 3 {
		t.Fatalf("got %d repo results, want 3", len(rep.Repos))
	}
	if r := rep.Repos[0]; r.Status != "unverified" || !strings.Contains(r.Error, "404") {
		t.Errorf("bad/issues result = %+v", r)
	}
	if r := rep.Repos[1]; r.Status != "ok" || r.Error != "" || r.Actionable != 1 {
		t.Errorf("acme/widgets result = %+v", r)
	}
	if r := rep.Repos[2]; r.Status != "unverified" || !strings.Contains(r.Error, "rate limit") {
		t.Errorf("bad/search result = %+v", r)
	}
	if len(rep.Errors) != 2 {
		t.Fatalf("errors = %+v, want 2", rep.Errors)
	}
	if rep.Errors[0].Repo != "bad/issues" || rep.Errors[1].Repo != "bad/search" {
		t.Errorf("errors = %+v, want bad/issues then bad/search", rep.Errors)
	}
	// A repo that failed before listing issues contributes no skipped/unverified findings.
	if len(rep.Skipped) != 0 {
		t.Errorf("skipped = %+v, want none", rep.Skipped)
	}
}

func TestDiscoverTimelineFailureMarksIssueUnverified(t *testing.T) {
	stub := &stubGH{
		merged: map[string]int{"acme/widgets": 1},
		issues: map[string]string{
			"acme/widgets": issuesJSON(
				fxIssue{Number: 1, Title: "fine", Updated: testNow.Add(-1 * time.Hour)},
				fxIssue{Number: 2, Title: "timeline broken", Updated: testNow.Add(-2 * time.Hour)},
			),
		},
		timelineErr: map[string]error{"acme/widgets#2": errors.New("gh api timeline: HTTP 502")},
	}

	rep := Discover(context.Background(), stub, []string{"acme/widgets"}, DiscoverOptions{Now: testNow})

	if len(rep.Issues) != 1 || rep.Issues[0].Number != 1 {
		t.Fatalf("actionable = %+v, want only #1", rep.Issues)
	}
	if len(rep.Skipped) != 1 {
		t.Fatalf("skipped = %+v, want the unverified issue", rep.Skipped)
	}
	u := rep.Skipped[0]
	if u.Number != 2 || u.Status != "unverified" || !strings.Contains(u.Error, "502") {
		t.Errorf("unverified issue = %+v", u)
	}
	if !strings.Contains(u.Reason, "unverified") || !strings.Contains(u.Reason, "502") {
		t.Errorf("unverified reason = %q", u.Reason)
	}
	r := rep.Repos[0]
	if r.Status != "ok" || r.Unverified != 1 || r.Actionable != 1 || r.Skipped != 0 {
		t.Errorf("repo result = %+v", r)
	}
}

func TestLinkedPRSummary(t *testing.T) {
	prs := []LinkedPR{
		{Repo: "a/r", Number: 1},
		{Repo: "a/r", Number: 2},
		{Repo: "a/r", Number: 3},
		{Repo: "a/r", Number: 4},
	}
	if got := linkedPRSummary(prs[:2]); got != "a/r#1, a/r#2" {
		t.Errorf("linkedPRSummary(2) = %q", got)
	}
	if got := linkedPRSummary(prs); got != "a/r#1, a/r#2, a/r#3 (+1 more)" {
		t.Errorf("linkedPRSummary(4) = %q", got)
	}
}

func TestDiscoverMerged30SearchCap(t *testing.T) {
	stub := &stubGH{
		merged: map[string]int{"acme/widgets": 1500},
		issues: map[string]string{
			"acme/widgets": issuesJSON(
				fxIssue{Number: 1, Title: "busy repo", Updated: testNow.Add(-1 * time.Hour)},
			),
		},
	}

	rep := Discover(context.Background(), stub, []string{"acme/widgets"}, DiscoverOptions{Now: testNow})

	r := rep.Repos[0]
	if r.Merged30 != 1500 || !r.Merged30Capped {
		t.Errorf("repo result = %+v, want merged30 1500 capped", r)
	}
	if len(rep.Issues) != 1 {
		t.Fatalf("issues = %+v", rep.Issues)
	}
	f := rep.Issues[0]
	if f.Merged30 != 1500 || f.Score != 1500 {
		t.Errorf("finding merged30/score = %d/%d, want 1500", f.Merged30, f.Score)
	}
	if !strings.Contains(f.Reason, "1000+ merged PRs in 30d") {
		t.Errorf("reason = %q, want 1000+ marker", f.Reason)
	}
}

func TestDiscoverEmptyRepoResultSlicesAreNonNil(t *testing.T) {
	stub := &stubGH{
		merged: map[string]int{"acme/widgets": 0},
		issues: map[string]string{"acme/widgets": issuesJSON()},
	}
	rep := Discover(context.Background(), stub, []string{"acme/widgets"}, DiscoverOptions{Now: testNow})
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"issues":[]`, `"skipped":[]`, `"errors":[]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("JSON missing %s: %s", want, b)
		}
	}
	if rep.Issues == nil || rep.Skipped == nil || rep.Errors == nil {
		t.Errorf("report slices must be non-nil: %+v", rep)
	}
	if len(rep.Issues) != 0 {
		t.Errorf("issues = %+v, want none", rep.Issues)
	}
}
