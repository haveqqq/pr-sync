package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Collection is the result of `pr-sync status`.
type Collection struct {
	Rows   []Row      `json:"prs"`
	Errors []RowError `json:"errors"`
}

// RowError records one PR whose lookup failed; other rows are unaffected.
type RowError struct {
	Ref   string `json:"ref"`
	Error string `json:"error"`
}

// CollectOptions tunes a status run.
type CollectOptions struct {
	Limit       int
	Concurrency int
	Now         time.Time
	// SearchArgs overrides the default `gh search prs` arguments (tests).
	SearchArgs []string
}

type searchPR struct {
	Number     int       `json:"number"`
	Title      string    `json:"title"`
	URL        string    `json:"url"`
	UpdatedAt  time.Time `json:"updatedAt"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
}

// prDetail is the `gh pr view --json` payload we consume.
type prDetail struct {
	Number            int             `json:"number"`
	Title             string          `json:"title"`
	URL               string          `json:"url"`
	UpdatedAt         time.Time       `json:"updatedAt"`
	BaseRefName       string          `json:"baseRefName"`
	HeadRefName       string          `json:"headRefName"`
	Mergeable         string          `json:"mergeable"`
	MergeStateStatus  string          `json:"mergeStateStatus"`
	ReviewDecision    string          `json:"reviewDecision"`
	StatusCheckRollup json.RawMessage `json:"statusCheckRollup"`
	Author            struct {
		Login string `json:"login"`
	} `json:"author"`
	HeadRepositoryOwner struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
	HeadRepository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"headRepository"`
	State string `json:"state"`
}

const prViewFields = "number,title,url,updatedAt,baseRefName,headRefName,mergeable,mergeStateStatus,reviewDecision,statusCheckRollup,author,headRepositoryOwner,headRepository"

// Collect gathers status for every open PR authored by the current gh account.
// A failing per-PR query yields a row marked with "?" plus an entry in Errors;
// it never aborts the run.
func Collect(ctx context.Context, gh Runner, opts CollectOptions) (Collection, error) {
	if opts.Limit <= 0 {
		opts.Limit = 50
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 4
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}

	searchArgs := opts.SearchArgs
	if searchArgs == nil {
		searchArgs = []string{"search", "prs", "--author", "@me", "--state", "open",
			"--limit", fmt.Sprint(opts.Limit),
			"--json", "number,title,url,updatedAt,repository"}
	}
	raw, err := gh.Out(ctx, searchArgs...)
	if err != nil {
		return Collection{}, fmt.Errorf("list open PRs: %w", err)
	}
	var found []searchPR
	if err := json.Unmarshal(raw, &found); err != nil {
		return Collection{}, fmt.Errorf("decode PR list: %w", err)
	}

	rows := make([]Row, len(found))
	sem := make(chan struct{}, opts.Concurrency)
	var wg sync.WaitGroup
	for i, sp := range found {
		slug := sp.Repository.NameWithOwner
		owner, repo, ok := strings.Cut(slug, "/")
		ref := Ref{Owner: owner, Repo: repo, Number: sp.Number}
		thisRow := Row{
			Ref:     ref,
			Repo:    slug,
			Number:  sp.Number,
			Title:   sp.Title,
			URL:     sp.URL,
			Updated: sp.UpdatedAt,
			Behind:  -1,
		}
		if !ok || owner == "" || repo == "" {
			thisRow.Error = fmt.Sprintf("unexpected repository name %q", slug)
			thisRow.Conflict, thisRow.CI, thisRow.Review = ConflictUnknown, CIUnknown, ReviewUnknown
			rows[i] = thisRow
			continue
		}
		rows[i] = thisRow
		wg.Add(1)
		go func(i int, ref Ref, seed Row) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rows[i] = collectOne(ctx, gh, ref, seed)
		}(i, ref, rows[i])
	}
	wg.Wait()
	for i := range rows {
		rows[i].Risk = RiskOf(rows[i]).String()
		rows[i].WaitingOn = WaitingOf(rows[i])
		rows[i].FailedChecks = failedCheckList(rows[i].Checks)
	}
	attachActivity(ctx, gh, rows)

	SortRows(rows)
	c := Collection{Rows: rows}
	for _, r := range rows {
		if r.Error != "" {
			c.Errors = append(c.Errors, RowError{Ref: r.Ref.String(), Error: r.Error})
		}
	}
	return c, nil
}

func collectOne(ctx context.Context, gh Runner, ref Ref, row Row) Row {
	raw, err := gh.Out(ctx, "pr", "view", fmt.Sprint(ref.Number), "--repo", ref.Slug(), "--json", prViewFields)
	if err != nil {
		row.Error = err.Error()
		row.Conflict, row.CI, row.Review = ConflictUnknown, CIUnknown, ReviewUnknown
		return row
	}
	var d prDetail
	if err := json.Unmarshal(raw, &d); err != nil {
		row.Error = "decode pr view: " + err.Error()
		row.Conflict, row.CI, row.Review = ConflictUnknown, CIUnknown, ReviewUnknown
		return row
	}
	if d.Title != "" {
		row.Title = d.Title
	}
	if d.URL != "" {
		row.URL = d.URL
	}
	if !d.UpdatedAt.IsZero() {
		row.Updated = d.UpdatedAt
	}
	row.Conflict = ConflictFrom(d.Mergeable, d.MergeStateStatus)
	row.HeadBranch = d.HeadRefName
	checks, err := ParseRollup(d.StatusCheckRollup)
	if err != nil {
		row.Error = "decode status checks: " + err.Error()
		row.CI = CIUnknown
	} else {
		row.Checks = checks
		row.CI = CIFromChecks(checks)
	}
	row.Review = ReviewFromDecision(d.ReviewDecision)

	cmp, err := compareBehind(ctx, gh, ref, d.BaseRefName, d.HeadRefName, d.HeadRepositoryOwner.Login)
	if err != nil {
		// Behind is auxiliary: keep the row, mark count unknown.
		if row.Error == "" {
			row.Error = err.Error()
		}
		return row
	}
	row.Behind = cmp.BehindBy
	return row
}

// failedCheckList turns the red checks of a rollup into the short list the
// panel shows inline. Nameless entries still count towards the verdict but
// cannot be named in the list.
func failedCheckList(checks []Check) []FailedCheck {
	red := FailedChecks(checks)
	out := make([]FailedCheck, 0, len(red))
	for _, c := range red {
		name, ok := checkKey(c)
		if !ok {
			continue
		}
		url := c.DetailsURL
		if url == "" {
			url = c.TargetURL
		}
		out = append(out, FailedCheck{Name: name, URL: url})
	}
	return out
}

// compareBehind asks the compare API how far head is behind base.
func compareBehind(ctx context.Context, gh Runner, ref Ref, base, headBranch, headOwner string) (Compare, error) {
	head := headBranch
	if headOwner != "" && !strings.EqualFold(headOwner, ref.Owner) {
		head = headOwner + ":" + headBranch
	}
	raw, err := gh.Out(ctx, "api", fmt.Sprintf("repos/%s/compare/%s...%s", ref.Slug(), base, head))
	if err != nil {
		return Compare{}, fmt.Errorf("compare %s...%s: %w", base, head, err)
	}
	return ParseCompare(raw)
}
