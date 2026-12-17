package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/haveqqq/pr-sync/internal/core"
)

// labelList collects comma-separated, possibly repeated --label flags; an issue
// matches when it carries ANY of the labels.
type labelList []string

func (l *labelList) String() string { return strings.Join(*l, ",") }

func (l *labelList) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		dup := false
		for _, existing := range *l {
			if strings.EqualFold(existing, part) {
				dup = true
				break
			}
		}
		if !dup {
			*l = append(*l, part)
		}
	}
	return nil
}

// runDiscover scans a repository list and prints the actionable issues, ranked
// the same way issue-radar ranked them: merged PRs in the last 30 days, then
// the most recently updated.
func runDiscover(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("discover", flag.ContinueOnError)
	fs.SetOutput(stderr)
	reposPath := fs.String("repos", "repos.txt", "repository list file, one owner/name per line")
	var labels labelList
	fs.Var(&labels, "label", "comma-separated labels; an issue matches if it has ANY of them (repeatable)")
	limit := fs.Int("limit", 30, "inspect at most N most-recently-updated open issues per repository")
	asJSON := fs.Bool("json", false, "emit structured JSON")
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	pos, err := parsePermuted(fs, args)
	if err != nil {
		return exitUsage
	}
	if len(pos) > 0 {
		fmt.Fprintf(stderr, "discover takes no positional arguments, got %q\n", pos[0])
		return exitUsage
	}
	if *limit < 1 {
		fmt.Fprintf(stderr, "error: --limit must be >= 1, got %d\n", *limit)
		return exitUsage
	}

	repos, err := core.LoadRepos(*reposPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return exitFailed
	}

	rep := core.Discover(ctx, ghRunner, repos, core.DiscoverOptions{
		Labels: []string(labels),
		Limit:  *limit,
		Now:    time.Now(),
	})
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return exitFailed
		}
		return exitOK
	}
	renderDiscoverTable(stdout, rep, !*noColor && colorAllowed(stdout))
	return exitOK
}

// ---------- table rendering ----------

type rowStyle int

const (
	rowActionable rowStyle = iota
	rowUnverified
)

type tableRow struct {
	repoNum     string
	age         string
	comments    string
	merged      string
	labels      string
	title       string
	reason      string
	style       rowStyle
	mergedCount int
}

func renderDiscoverTable(w io.Writer, rep core.Report, color bool) {
	ui := painter{on: color}
	cappedByRepo := map[string]bool{}
	for _, r := range rep.Repos {
		cappedByRepo[r.Repo] = r.Merged30Capped
	}

	var rows []tableRow
	for _, f := range rep.Issues {
		rows = append(rows, findingRow(f, rep.GeneratedAt, rowActionable, cappedByRepo[f.Repo]))
	}
	for _, f := range rep.Skipped {
		if f.Status == "unverified" {
			rows = append(rows, findingRow(f, rep.GeneratedAt, rowUnverified, cappedByRepo[f.Repo]))
		}
	}
	for _, r := range rep.Repos {
		if r.Status == "unverified" {
			rows = append(rows, tableRow{
				repoNum: r.Repo,
				age:     "-", comments: "-", merged: "-", labels: "-", title: "-",
				reason: "unverified: " + r.Error,
				style:  rowUnverified,
			})
		}
	}

	if len(rows) == 0 {
		fmt.Fprintln(w, "No actionable issues found.")
	} else {
		issueW := displayWidth("REPO#NUM")
		for _, r := range rows {
			if n := displayWidth(r.repoNum); n > issueW {
				issueW = n
			}
		}
		if issueW > 40 {
			issueW = 40
		}
		const (
			ageW      = 4
			commentsW = 8
			mergedW   = 8
			labelsW   = 22
			titleW    = 40
		)
		fmt.Fprintf(w, "%s  %s  %s  %s  %s  %s  %s\n",
			pad("REPO#NUM", issueW), pad("AGE", ageW), pad("COMMENTS", commentsW),
			pad("MERGED30", mergedW), pad("LABELS", labelsW), pad("TITLE", titleW), "REASON")

		for _, r := range rows {
			repoCell := pad(truncate(r.repoNum, issueW), issueW)
			ageCell := pad(r.age, ageW)
			commentsCell := pad(r.comments, commentsW)
			mergedCell := pad(r.merged, mergedW)
			labelsCell := pad(truncate(r.labels, labelsW), labelsW)
			titleCell := pad(truncate(r.title, titleW), titleW)
			reasonCell := r.reason
			if r.style == rowUnverified {
				reasonCell = ui.red(reasonCell)
			} else {
				if r.mergedCount > 0 {
					mergedCell = ui.green(mergedCell)
				} else {
					mergedCell = ui.yellow(mergedCell)
				}
				labelsCell = ui.dim(labelsCell)
			}
			fmt.Fprintf(w, "%s  %s  %s  %s  %s  %s  %s\n",
				repoCell, ageCell, commentsCell, mergedCell, labelsCell, titleCell, reasonCell)
		}
	}
	fmt.Fprintf(w, "\n%s\n", discoverSummary(rep))
}

func findingRow(f core.Finding, now time.Time, style rowStyle, capped bool) tableRow {
	comments := strconv.Itoa(f.Comments)
	if f.CommentsTruncated {
		comments = strconv.Itoa(core.CommentsPage) + "+"
	}
	merged := strconv.Itoa(f.Merged30)
	if capped {
		merged = strconv.Itoa(core.SearchResultCap) + "+"
	}
	labels := strings.Join(f.Labels, ",")
	if labels == "" {
		labels = "-"
	}
	reason := f.Reason
	if style == rowUnverified && f.Error != "" {
		reason = "unverified: " + f.Error
	}
	return tableRow{
		repoNum:     fmt.Sprintf("%s#%d", f.Repo, f.Number),
		age:         core.HumanAgo(now, f.CreatedAt),
		comments:    comments,
		merged:      merged,
		labels:      labels,
		title:       f.Title,
		reason:      reason,
		style:       style,
		mergedCount: f.Merged30,
	}
}

func discoverSummary(rep core.Report) string {
	skipped, unverifiedIssues := 0, 0
	for _, f := range rep.Skipped {
		if f.Status == "unverified" {
			unverifiedIssues++
		} else {
			skipped++
		}
	}
	unverifiedRepos := 0
	for _, r := range rep.Repos {
		if r.Status == "unverified" {
			unverifiedRepos++
		}
	}
	parts := []string{
		fmt.Sprintf("%d actionable", len(rep.Issues)),
		fmt.Sprintf("%d skipped", skipped),
		fmt.Sprintf("%d unverified issue%s", unverifiedIssues, plural(unverifiedIssues)),
		fmt.Sprintf("%d unverified repo%s", unverifiedRepos, plural(unverifiedRepos)),
	}
	line := strings.Join(parts, ", ")
	line += fmt.Sprintf(" · %d repo%s scanned", len(rep.Repos), plural(len(rep.Repos)))
	if len(rep.Options.Labels) > 0 {
		line += " · labels: " + strings.Join(rep.Options.Labels, ",")
	}
	return line
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
