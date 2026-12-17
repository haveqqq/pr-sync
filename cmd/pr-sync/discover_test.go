package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// ---------- fixtures ----------

type fxComment struct{ author, body string }

type fxIssue struct {
	number    int
	title     string
	labels    []string
	assignees []string
	updatedAt string
	comments  []fxComment
}

// issueListJSON renders the subset of `gh issue list --json` the discover
// command consumes.
func issueListJSON(issues ...fxIssue) string {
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
		CreatedAt string     `json:"createdAt"`
		UpdatedAt string     `json:"updatedAt"`
		Labels    []label    `json:"labels"`
		Assignees []assignee `json:"assignees"`
		Comments  []comment  `json:"comments"`
	}
	out := make([]issue, 0, len(issues))
	for _, in := range issues {
		it := issue{
			Number: in.number, Title: in.title,
			URL: fmt.Sprintf("https://github.com/acme/widgets/issues/%d", in.number),
			// A created stamp one day before the update keeps the AGE column sane.
			CreatedAt: dayBefore(in.updatedAt), UpdatedAt: in.updatedAt,
			Labels: []label{}, Assignees: []assignee{}, Comments: []comment{},
		}
		for _, l := range in.labels {
			it.Labels = append(it.Labels, label{Name: l})
		}
		for _, a := range in.assignees {
			it.Assignees = append(it.Assignees, assignee{Login: a})
		}
		for _, c := range in.comments {
			cm := comment{Body: c.body}
			cm.Author.Login = c.author
			it.Comments = append(it.Comments, cm)
		}
		out = append(out, it)
	}
	blob, err := json.Marshal(out)
	if err != nil {
		panic(err)
	}
	return string(blob)
}

func dayBefore(stamp string) string {
	// The fixtures are same-day stamps; subtracting a day via string surgery
	// would be error-prone, so just use a fixed earlier date.
	_ = stamp
	return "2026-12-10T00:00:00Z"
}

// crossRefPRJSON is one timeline event pointing at a pull request.
func crossRefPRJSON(repo string, number int, state string, merged bool) string {
	mergedAt := "null"
	if merged {
		mergedAt = `"2026-12-01T00:00:00Z"`
	}
	return fmt.Sprintf(`{"event":"cross-referenced","source":{"issue":{"number":%d,"title":"PR %d",
		"state":%q,"html_url":"https://github.com/%s/pull/%d","repository":{"full_name":%q},
		"pull_request":{"html_url":"https://github.com/%s/pull/%d","merged_at":%s}}}}`,
		number, number, state, repo, number, repo, repo, number, mergedAt)
}

// fakeDiscoverGH answers issue list, search and timeline calls from fixtures.
type fakeDiscoverGH struct {
	merged      map[string]int
	mergedErr   map[string]error
	issues      map[string]string
	issuesErr   map[string]error
	timelines   map[string]string
	timelineErr map[string]error
	calls       []string
}

func (f *fakeDiscoverGH) fn(args ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch {
	case len(args) >= 2 && args[0] == "issue" && args[1] == "list":
		repo := flagValue(args, "--repo")
		key := repo
		if label := flagValue(args, "--label"); label != "" {
			key = repo + "|" + label
		}
		if err := f.issuesErr[key]; err != nil {
			return nil, err
		}
		out, ok := f.issues[key]
		if !ok {
			return nil, fmt.Errorf("no issue fixture for %q", key)
		}
		return []byte(out), nil
	case strings.Contains(strings.Join(args, " "), "search/issues"):
		repo := ""
		for _, a := range args {
			if strings.HasPrefix(a, "q=repo:") {
				repo = strings.SplitN(strings.TrimPrefix(a, "q=repo:"), " ", 2)[0]
			}
		}
		if err := f.mergedErr[repo]; err != nil {
			return nil, err
		}
		n, ok := f.merged[repo]
		if !ok {
			return nil, fmt.Errorf("no merged30 fixture for %q", repo)
		}
		return []byte(fmt.Sprintf(`{"total_count":%d,"incomplete_results":false,"items":[]}`, n)), nil
	case len(args) >= 2 && args[0] == "api":
		m := regexp.MustCompile(`^repos/([^/]+/[^/]+)/issues/(\d+)/timeline`).FindStringSubmatch(args[1])
		if m == nil {
			return nil, fmt.Errorf("unexpected api path %q", args[1])
		}
		key := m[1] + "#" + m[2]
		if err := f.timelineErr[key]; err != nil {
			return nil, err
		}
		out, ok := f.timelines[key]
		if !ok {
			return []byte("[]"), nil
		}
		return []byte(out), nil
	}
	return nil, fmt.Errorf("unexpected gh call %v", args)
}

func (f *fakeDiscoverGH) sawCall() func(sub string) bool {
	return func(sub string) bool {
		for _, c := range f.calls {
			if strings.Contains(c, sub) {
				return true
			}
		}
		return false
	}
}

func flagValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

// writeRepos drops a repository list in a temp dir and returns its path.
func writeRepos(t *testing.T, repos ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "repos.txt")
	if err := os.WriteFile(path, []byte(strings.Join(repos, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func watchGH(t *testing.T, f *fakeDiscoverGH) *fakeDiscoverGH {
	t.Helper()
	swapGH(t, f.fn)
	return f
}

// ---------- tests ----------

func TestRunDiscoverTable(t *testing.T) {
	f := watchGH(t, &fakeDiscoverGH{
		merged: map[string]int{"acme/widgets": 5, "acme/gadgets": 12},
		issues: map[string]string{
			"acme/widgets": issueListJSON(
				fxIssue{number: 1, title: "already assigned", assignees: []string{"alice"}, updatedAt: "2026-12-16T11:00:00Z"},
				fxIssue{number: 2, title: "has linked pr", updatedAt: "2026-12-16T10:00:00Z"},
				fxIssue{number: 3, title: "newer actionable", labels: []string{"good-first-issue"}, updatedAt: "2026-12-16T10:00:00Z"},
				fxIssue{number: 4, title: "older actionable", labels: []string{"help-wanted"}, updatedAt: "2026-12-14T12:00:00Z"},
			),
			"acme/gadgets": issueListJSON(
				fxIssue{number: 10, title: "gadget issue", updatedAt: "2026-12-13T12:00:00Z"},
			),
		},
		timelines: map[string]string{
			"acme/widgets#2": "[" + crossRefPRJSON("acme/widgets", 30, "open", false) + "]",
		},
	})

	var out, errOut bytes.Buffer
	if code := run([]string{"discover", "--repos", writeRepos(t, "acme/widgets", "acme/gadgets")}, &out, &errOut); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{"REPO#NUM", "AGE", "COMMENTS", "MERGED30", "LABELS", "TITLE", "REASON",
		"acme/gadgets#10", "acme/widgets#3", "acme/widgets#4", "good-first-issue",
		"5 merged PRs in 30d", "unclaimed", "no linked PR",
		"3 actionable, 2 skipped, 0 unverified issues, 0 unverified repos", "2 repos scanned"} {
		if !strings.Contains(text, want) {
			t.Fatalf("table missing %q:\n%s", want, text)
		}
	}
	// Ranking is merged30 desc: gadgets (12) above widgets (5); ties break on update.
	if strings.Index(text, "acme/gadgets#10") > strings.Index(text, "acme/widgets#3") {
		t.Fatalf("ranking ignored merged30:\n%s", text)
	}
	if strings.Index(text, "acme/widgets#3") > strings.Index(text, "acme/widgets#4") {
		t.Fatalf("ranking ignored updated_at on a tie:\n%s", text)
	}
	// Claimed and linked-PR issues are skipped, so they are not table rows.
	for _, gone := range []string{"already assigned", "has linked pr"} {
		if strings.Contains(text, gone) {
			t.Fatalf("skipped issue %q leaked into the table:\n%s", gone, text)
		}
	}
	if strings.Contains(text, "\x1b[") {
		t.Fatalf("buffered output emitted ANSI colors:\n%s", text)
	}
	// The gh commands issue-radar documented are the ones pr-sync runs.
	saw := f.sawCall()
	for _, want := range []string{
		"issue list --repo acme/widgets --state open --limit 30 --search sort:updated-desc",
		"api -X GET search/issues -f q=repo:acme/widgets is:pr is:merged merged:>=",
		"api repos/acme/widgets/issues/4/timeline?per_page=100",
	} {
		if !saw(want) {
			t.Fatalf("missing gh call %q:\n%s", want, strings.Join(f.calls, "\n"))
		}
	}
}

func TestRunDiscoverUnverifiedRepoIsIsolated(t *testing.T) {
	watchGH(t, &fakeDiscoverGH{
		merged:    map[string]int{"acme/widgets": 4, "bad/issues": 1},
		issuesErr: map[string]error{"bad/issues": errors.New("gh: HTTP 404: Not Found")},
		issues: map[string]string{
			"acme/widgets": issueListJSON(fxIssue{number: 7, title: "still works", updatedAt: "2026-12-16T10:00:00Z"}),
		},
	})

	var out, errOut bytes.Buffer
	code := run([]string{"discover", "--repos", writeRepos(t, "bad/issues", "acme/widgets")}, &out, &errOut)
	if code != exitOK {
		t.Fatalf("a failing repository must not abort the run: exit %d\n%s", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, "acme/widgets#7") || !strings.Contains(text, "404") {
		t.Fatalf("healthy repo row or error row missing:\n%s", text)
	}
	if !strings.Contains(text, "1 unverified repo") || !strings.Contains(text, "2 repos scanned") {
		t.Fatalf("summary did not isolate the failure:\n%s", text)
	}
}

func TestRunDiscoverEmptyResult(t *testing.T) {
	watchGH(t, &fakeDiscoverGH{
		merged: map[string]int{"acme/widgets": 1},
		issues: map[string]string{
			"acme/widgets": issueListJSON(fxIssue{number: 1, title: "claimed", assignees: []string{"alice"}, updatedAt: "2026-12-16T10:00:00Z"}),
		},
	})
	var out, errOut bytes.Buffer
	if code := run([]string{"discover", "--repos", writeRepos(t, "acme/widgets")}, &out, &errOut); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "No actionable issues found.") {
		t.Fatalf("empty table text missing:\n%s", out.String())
	}
}

// TestRunDiscoverJSONKeepsIssueRadarFields pins the CLI-level contract: the
// JSON keys are issue-radar's, so existing consumers and pipes keep working.
func TestRunDiscoverJSONKeepsIssueRadarFields(t *testing.T) {
	watchGH(t, &fakeDiscoverGH{
		merged: map[string]int{"acme/widgets": 5},
		issues: map[string]string{
			"acme/widgets": issueListJSON(
				fxIssue{number: 1, title: "claimed by comment", updatedAt: "2026-12-16T10:00:00Z",
					comments: []fxComment{{author: "bob", body: "/claim"}}},
				fxIssue{number: 2, title: "actionable", updatedAt: "2026-12-16T09:00:00Z"},
			),
		},
	})
	var out, errOut bytes.Buffer
	if code := run([]string{"discover", "--repos", writeRepos(t, "acme/widgets"), "--json"}, &out, &errOut); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}

	var body map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &body); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
	}
	topKeys := make([]string, 0, len(body))
	for k := range body {
		topKeys = append(topKeys, k)
	}
	sort.Strings(topKeys)
	if got, want := strings.Join(topKeys, ","), "errors,generated_at,issues,options,repos,skipped"; got != want {
		t.Fatalf("top-level keys = %s, want %s", got, want)
	}
	for _, want := range []string{`"merged30_capped"`, `"comments_truncated"`, `"has_linked_pr"`, `"claim_source"`,
		`"claimed_by"`, `"linked_prs"`, `"unverified_issues"`, `"window_days"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("JSON is missing issue-radar field %s:\n%s", want, out.String())
		}
	}
	if !strings.Contains(out.String(), `"claim_source": "/claim"`) || !strings.Contains(out.String(), `"claimed_by": "bob"`) {
		t.Errorf("claim fields lost their issue-radar values:\n%s", out.String())
	}
}

func TestRunDiscoverLabelsAndLimit(t *testing.T) {
	f := watchGH(t, &fakeDiscoverGH{
		merged: map[string]int{"acme/widgets": 3},
		issues: map[string]string{
			"acme/widgets|good-first-issue": issueListJSON(fxIssue{number: 1, title: "gfi", updatedAt: "2026-12-16T10:00:00Z"}),
			"acme/widgets|help-wanted":      issueListJSON(fxIssue{number: 2, title: "hw", updatedAt: "2026-12-16T09:00:00Z"}),
		},
	})
	var out, errOut bytes.Buffer
	code := run([]string{"discover", "--repos", writeRepos(t, "acme/widgets"),
		"--label", "good-first-issue,HELP-WANTED", "--label", "good-first-issue", "--limit", "5"}, &out, &errOut)
	if code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, "labels: good-first-issue,HELP-WANTED") {
		t.Fatalf("summary did not list the deduplicated labels:\n%s", text)
	}
	for _, want := range []string{"--label good-first-issue", "--label HELP-WANTED", "--limit 5"} {
		if !f.sawCall()(want) {
			t.Fatalf("missing gh arg %q:\n%s", want, strings.Join(f.calls, "\n"))
		}
	}
	// The duplicate label must not cause a second query for the same label.
	if n := strings.Count(strings.Join(f.calls, "\n"), "--label good-first-issue"); n != 1 {
		t.Fatalf("good-first-issue queried %d times, want 1", n)
	}
}

func TestRunDiscoverUsageErrors(t *testing.T) {
	swapGH(t, func(args ...string) ([]byte, error) {
		return nil, fmt.Errorf("discover must not call gh on a usage error: %v", args)
	})
	repos := writeRepos(t, "acme/widgets")
	cases := []struct {
		name string
		args []string
		want int
		note string
	}{
		{"zero limit", []string{"discover", "--repos", repos, "--limit", "0"}, exitUsage, "--limit must be >= 1"},
		{"positional", []string{"discover", "--repos", repos, "extra"}, exitUsage, "takes no positional arguments"},
		{"missing repos file", []string{"discover", "--repos", filepath.Join(t.TempDir(), "nope.txt")}, exitFailed, "error"},
		{"unknown flag", []string{"discover", "--repos", repos, "--nope"}, exitUsage, "flag provided but not defined"},
	}
	for _, tc := range cases {
		var out, errOut bytes.Buffer
		if code := run(tc.args, &out, &errOut); code != tc.want {
			t.Errorf("%s: exit code = %d, want %d\nstderr:\n%s", tc.name, code, tc.want, errOut.String())
		}
		if !strings.Contains(errOut.String(), tc.note) {
			t.Errorf("%s: stderr missing %q:\n%s", tc.name, tc.note, errOut.String())
		}
	}
}

func TestUsageMentionsDiscover(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"help"}, &out, &errOut); code != exitOK {
		t.Fatalf("help exit code = %d\n%s", code, errOut.String())
	}
	for _, want := range []string{"discover", "--repos FILE", "--label L1,L2", "--no-color"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("usage is missing %q:\n%s", want, out.String())
		}
	}
}
