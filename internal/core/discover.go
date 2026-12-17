package core

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// ActivityWindowDays is the maintainer-activity window for merged PRs.
	ActivityWindowDays = 30
	// CommentsPage is how many comments `gh issue list --json comments` embeds
	// (the first page); /claim detection only sees those.
	CommentsPage = 100
	// TimelinePage is the timeline page size requested per issue.
	TimelinePage = 100
	// SearchResultCap is the GitHub search API's 1,000-result window.
	SearchResultCap = 1000

	issueListFields = "number,title,url,labels,createdAt,updatedAt,assignees,comments"
)

// ReportOptions echoes the scan settings so JSON consumers can interpret the result.
type ReportOptions struct {
	Labels     []string `json:"labels"`
	Limit      int      `json:"limit"`
	WindowDays int      `json:"window_days"`
}

// Report is the full result of Discover. Slices are always non-nil so the JSON
// shape stays stable (`[]`, never `null`).
type Report struct {
	GeneratedAt time.Time     `json:"generated_at"`
	Options     ReportOptions `json:"options"`
	Repos       []RepoResult  `json:"repos"`
	Issues      []Finding     `json:"issues"`  // actionable, ranked
	Skipped     []Finding     `json:"skipped"` // filtered out or unverified
	Errors      []RepoError   `json:"errors"`  // repo-level failures
}

// RepoResult is the per-repository summary, in input order.
type RepoResult struct {
	Repo           string `json:"repo"`
	Status         string `json:"status"` // "ok" | "unverified"
	Merged30       int    `json:"merged30"`
	Merged30Capped bool   `json:"merged30_capped"`
	IssuesScanned  int    `json:"issues_scanned"`
	Actionable     int    `json:"actionable"`
	Skipped        int    `json:"skipped"`
	Unverified     int    `json:"unverified_issues"`
	Error          string `json:"error,omitempty"`
}

// RepoError repeats a repo-level failure for consumers that only watch errors.
type RepoError struct {
	Repo  string `json:"repo"`
	Error string `json:"error"`
}

// LinkedPR is a pull request found in an issue's timeline cross-references.
type LinkedPR struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	State  string `json:"state"` // open | closed
	Merged bool   `json:"merged"`
}

// Finding is one inspected issue. For actionable issues it carries rank,
// score (= merged30) and the reasons behind it; for skipped ones it records
// why it was filtered out.
type Finding struct {
	Rank              int        `json:"rank,omitempty"` // 1-based within issues
	Repo              string     `json:"repo"`
	Number            int        `json:"number"`
	Title             string     `json:"title"`
	URL               string     `json:"url"`
	Status            string     `json:"status"` // "ok" | "unverified"
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	Comments          int        `json:"comments"`
	CommentsTruncated bool       `json:"comments_truncated"` // true when comments hit the 100-comment page
	Labels            []string   `json:"labels"`
	Assignees         []string   `json:"assignees"`
	Claimed           bool       `json:"claimed"`
	ClaimSource       string     `json:"claim_source,omitempty"` // "assignee" | "/claim"
	ClaimedBy         string     `json:"claimed_by,omitempty"`
	HasLinkedPR       bool       `json:"has_linked_pr"`
	LinkedPRs         []LinkedPR `json:"linked_prs"`
	Merged30          int        `json:"merged30"`
	Score             int        `json:"score"` // = merged30; ties break on updated_at desc
	Reason            string     `json:"reason"`
	Reasons           []string   `json:"reasons"`
	Error             string     `json:"error,omitempty"`
}

// DiscoverOptions tunes a scan.
type DiscoverOptions struct {
	Labels      []string
	Limit       int
	Now         time.Time
	Concurrency int
}

type repoOutcome struct {
	result  RepoResult
	issues  []Finding
	skipped []Finding
}

// Discover inspects every repository and ranks the actionable issues. A failure in
// one repository marks only that repository unverified; it never aborts the run.
func Discover(ctx context.Context, gh Runner, repos []string, opts DiscoverOptions) Report {
	if opts.Limit <= 0 {
		opts.Limit = 30
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 4
	}
	rep := Report{
		GeneratedAt: opts.Now.UTC().Truncate(time.Second),
		Options: ReportOptions{
			Labels:     append([]string{}, opts.Labels...),
			Limit:      opts.Limit,
			WindowDays: ActivityWindowDays,
		},
		Repos:   make([]RepoResult, len(repos)),
		Issues:  []Finding{},
		Skipped: []Finding{},
		Errors:  []RepoError{},
	}
	if rep.Options.Labels == nil {
		rep.Options.Labels = []string{}
	}

	sem := make(chan struct{}, opts.Concurrency)      // bounds repos inspected at once
	issueSem := make(chan struct{}, opts.Concurrency) // bounds timeline lookups at once
	outcomes := make([]repoOutcome, len(repos))
	var wg sync.WaitGroup
	for i, slug := range repos {
		wg.Add(1)
		go func(i int, slug string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			outcomes[i] = scanRepo(ctx, gh, slug, opts, issueSem)
		}(i, slug)
	}
	wg.Wait()

	for i, o := range outcomes {
		rep.Repos[i] = o.result
		rep.Issues = append(rep.Issues, o.issues...)
		rep.Skipped = append(rep.Skipped, o.skipped...)
		if o.result.Status == "unverified" {
			rep.Errors = append(rep.Errors, RepoError{Repo: o.result.Repo, Error: o.result.Error})
		}
	}

	// Ranking: merged30 desc, then updated desc, then repo/number for stability.
	sort.SliceStable(rep.Issues, func(i, j int) bool {
		a, b := rep.Issues[i], rep.Issues[j]
		if a.Merged30 != b.Merged30 {
			return a.Merged30 > b.Merged30
		}
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		return a.Number < b.Number
	})
	for i := range rep.Issues {
		rep.Issues[i].Rank = i + 1
	}
	sort.SliceStable(rep.Skipped, func(i, j int) bool {
		a, b := rep.Skipped[i], rep.Skipped[j]
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		return a.Number < b.Number
	})
	return rep
}

func scanRepo(ctx context.Context, gh Runner, slug string, opts DiscoverOptions, issueSem chan struct{}) repoOutcome {
	res := RepoResult{Repo: slug, Status: "ok"}
	merged, capped, err := mergedLast30(ctx, gh, slug, opts.Now)
	if err != nil {
		return unverifiedRepo(res, err)
	}
	res.Merged30, res.Merged30Capped = merged, capped

	issues, err := listIssues(ctx, gh, slug, opts)
	if err != nil {
		return unverifiedRepo(res, err)
	}
	res.IssuesScanned = len(issues)

	findings := make([]Finding, len(issues))
	var wg sync.WaitGroup
	for i, it := range issues {
		wg.Add(1)
		go func(i int, it issueList) {
			defer wg.Done()
			issueSem <- struct{}{}
			defer func() { <-issueSem }()
			findings[i] = inspectIssue(ctx, gh, slug, it, merged, opts.Now)
		}(i, it)
	}
	wg.Wait()

	out := repoOutcome{result: res}
	for _, f := range findings {
		switch {
		case f.Status == "unverified":
			out.result.Unverified++
			out.skipped = append(out.skipped, f)
		case f.Claimed || f.HasLinkedPR:
			out.result.Skipped++
			out.skipped = append(out.skipped, f)
		default:
			out.result.Actionable++
			out.issues = append(out.issues, f)
		}
	}
	return out
}

func unverifiedRepo(res RepoResult, err error) repoOutcome {
	res.Status = "unverified"
	res.Error = err.Error()
	return repoOutcome{result: res}
}

// ---------- gh calls ----------

type issueList struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
	Comments []issueComment `json:"comments"`
}

type issueComment struct {
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
	Body string `json:"body"`
}

// listIssues returns up to opts.Limit open issues, newest-updated first.
// With multiple labels an issue matches if it has ANY of them: each label is
// queried separately and the results are merged by issue number.
func listIssues(ctx context.Context, gh Runner, slug string, opts DiscoverOptions) ([]issueList, error) {
	queries := opts.Labels
	if len(queries) == 0 {
		queries = []string{""}
	}
	var all []issueList
	seen := map[int]bool{}
	for _, label := range queries {
		part, err := listIssuesLabel(ctx, gh, slug, label, opts.Limit)
		if err != nil {
			return nil, err
		}
		for _, it := range part {
			if seen[it.Number] {
				continue
			}
			seen[it.Number] = true
			all = append(all, it)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].UpdatedAt.After(all[j].UpdatedAt) })
	if len(all) > opts.Limit {
		all = all[:opts.Limit]
	}
	return all, nil
}

func listIssuesLabel(ctx context.Context, gh Runner, slug, label string, limit int) ([]issueList, error) {
	// sort:updated-desc makes --limit mean "the N most recently updated issues".
	args := []string{"issue", "list", "--repo", slug, "--state", "open", "--limit", strconv.Itoa(limit),
		"--search", "sort:updated-desc", "--json", issueListFields}
	if label != "" {
		args = append(args, "--label", label)
	}
	raw, err := gh.Out(ctx, args...)
	if err != nil {
		return nil, err
	}
	var out []issueList
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode issue list for %s: %w", slug, err)
	}
	return out, nil
}

// mergedLast30 counts PRs merged in the last 30 days via the search API.
// The second result is true when total_count exceeds the search API's 1,000
// result window, i.e. the count beyond 1000 is not verifiable from the API.
func mergedLast30(ctx context.Context, gh Runner, slug string, now time.Time) (int, bool, error) {
	since := now.UTC().AddDate(0, 0, -ActivityWindowDays).Format("2006-01-02")
	q := fmt.Sprintf("repo:%s is:pr is:merged merged:>=%s", slug, since)
	// gh api defaults to POST once -f is present; search/issues only answers GET.
	raw, err := gh.Out(ctx, "api", "-X", "GET", "search/issues", "-f", "q="+q, "-f", "per_page=1")
	if err != nil {
		return 0, false, err
	}
	var out struct {
		TotalCount int `json:"total_count"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, false, fmt.Errorf("decode merged PR count for %s: %w", slug, err)
	}
	return out.TotalCount, out.TotalCount > SearchResultCap, nil
}

type timelineEvent struct {
	Event  string `json:"event"`
	Source *struct {
		Issue *struct {
			Number     int    `json:"number"`
			Title      string `json:"title"`
			State      string `json:"state"`
			HTMLURL    string `json:"html_url"`
			Repository *struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
			PullRequest *struct {
				HTMLURL  string     `json:"html_url"`
				MergedAt *time.Time `json:"merged_at"`
			} `json:"pull_request"`
		} `json:"issue"`
	} `json:"source"`
}

// linkedPRs reads one page of the issue timeline and returns the distinct
// pull requests that cross-reference the issue. Cross-references from plain
// issues (no pull_request object) are ignored.
func linkedPRs(ctx context.Context, gh Runner, slug string, number int) ([]LinkedPR, error) {
	raw, err := gh.Out(ctx, "api", fmt.Sprintf("repos/%s/issues/%d/timeline?per_page=%d", slug, number, TimelinePage))
	if err != nil {
		return nil, err
	}
	var events []timelineEvent
	if err := json.Unmarshal(raw, &events); err != nil {
		return nil, fmt.Errorf("decode timeline for %s#%d: %w", slug, number, err)
	}
	prs := []LinkedPR{}
	seen := map[string]bool{}
	for _, ev := range events {
		if ev.Event != "cross-referenced" || ev.Source == nil || ev.Source.Issue == nil {
			continue
		}
		src := ev.Source.Issue
		if src.PullRequest == nil {
			continue
		}
		repo := slug
		if src.Repository != nil && src.Repository.FullName != "" {
			repo = src.Repository.FullName
		}
		key := fmt.Sprintf("%s#%d", repo, src.Number)
		if seen[key] {
			continue
		}
		seen[key] = true
		url := src.PullRequest.HTMLURL
		if url == "" {
			url = src.HTMLURL
		}
		if url == "" {
			url = fmt.Sprintf("https://github.com/%s/pull/%d", repo, src.Number)
		}
		prs = append(prs, LinkedPR{
			Repo:   repo,
			Number: src.Number,
			Title:  src.Title,
			URL:    url,
			State:  src.State,
			Merged: src.PullRequest.MergedAt != nil,
		})
	}
	return prs, nil
}

// ---------- per-issue judgement ----------

func inspectIssue(ctx context.Context, gh Runner, slug string, it issueList, merged int, now time.Time) Finding {
	f := Finding{
		Repo:              slug,
		Number:            it.Number,
		Title:             it.Title,
		URL:               it.URL,
		Status:            "ok",
		CreatedAt:         it.CreatedAt,
		UpdatedAt:         it.UpdatedAt,
		Comments:          len(it.Comments),
		CommentsTruncated: len(it.Comments) >= CommentsPage,
		Labels:            []string{},
		Assignees:         []string{},
		LinkedPRs:         []LinkedPR{},
		Merged30:          merged,
		Score:             merged,
	}
	for _, l := range it.Labels {
		f.Labels = append(f.Labels, l.Name)
	}
	for _, a := range it.Assignees {
		f.Assignees = append(f.Assignees, a.Login)
	}

	var reasons []string
	if len(f.Assignees) > 0 {
		f.Claimed = true
		f.ClaimSource = "assignee"
		f.ClaimedBy = strings.Join(f.Assignees, ", ")
		reasons = append(reasons, fmt.Sprintf("claimed: assigned to @%s", f.ClaimedBy))
	} else if author, ok := claimComment(it.Comments); ok {
		f.Claimed = true
		f.ClaimSource = "/claim"
		f.ClaimedBy = author
		if author != "" {
			reasons = append(reasons, fmt.Sprintf("claimed: /claim by @%s", author))
		} else {
			reasons = append(reasons, "claimed: /claim comment")
		}
	}

	// Always fetch the timeline so has_linked_pr is accurate for every issue.
	prs, err := linkedPRs(ctx, gh, slug, it.Number)
	if err != nil {
		if !f.Claimed {
			f.Status = "unverified"
			f.Error = err.Error()
			f.Reason = "unverified: " + err.Error()
			f.Reasons = []string{f.Reason}
			return f
		}
		// Already filtered as claimed; linked-PR state stays unknown.
	} else {
		f.LinkedPRs = prs
		f.HasLinkedPR = len(prs) > 0
	}

	if f.Claimed || f.HasLinkedPR {
		if f.HasLinkedPR {
			reasons = append(reasons, "has linked PR: "+linkedPRSummary(prs))
		}
		f.Reasons = reasons
		f.Reason = strings.Join(reasons, "; ")
		return f
	}

	reasons = append(reasons, "unclaimed", "no linked PR")
	if merged > SearchResultCap {
		reasons = append(reasons, fmt.Sprintf("%d+ merged PRs in 30d", SearchResultCap))
	} else {
		reasons = append(reasons, fmt.Sprintf("%d merged PRs in 30d", merged))
	}
	reasons = append(reasons, "updated "+updatedPhrase(now, f.UpdatedAt))
	f.Reasons = reasons
	f.Reason = strings.Join(reasons, "; ")
	return f
}

func claimComment(comments []issueComment) (string, bool) {
	for _, c := range comments {
		if HasClaim(c.Body) {
			return c.Author.Login, true
		}
	}
	return "", false
}

func linkedPRList(prs []LinkedPR) string {
	parts := make([]string, len(prs))
	for i, p := range prs {
		parts[i] = fmt.Sprintf("%s#%d", p.Repo, p.Number)
	}
	return strings.Join(parts, ", ")
}

// linkedPRSummary keeps the reason line readable when an issue has many
// cross-references; JSON still carries the full linked_prs list.
func linkedPRSummary(prs []LinkedPR) string {
	const shown = 3
	if len(prs) <= shown {
		return linkedPRList(prs)
	}
	return fmt.Sprintf("%s (+%d more)", linkedPRList(prs[:shown]), len(prs)-shown)
}

// HasClaim reports whether body contains a /claim command token: the "/claim"
// substring (case-insensitive) not adjacent to ASCII letters, digits or "_".
// That keeps "/claimed", "/claiming" and URLs like example.com/claim out.
func HasClaim(body string) bool {
	const token = "/claim"
	lower := strings.ToLower(body)
	for from := 0; ; {
		j := strings.Index(lower[from:], token)
		if j < 0 {
			return false
		}
		j += from
		beforeOK := j == 0 || !isWordByte(lower[j-1])
		after := j + len(token)
		afterOK := after == len(lower) || !isWordByte(lower[after])
		if beforeOK && afterOK {
			return true
		}
		from = j + 1
	}
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_'
}

func updatedPhrase(now, t time.Time) string {
	ago := HumanAgo(now, t)
	if ago == "now" {
		return "just now"
	}
	return ago + " ago"
}
