package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haveqqq/pr-sync/internal/core"
	"github.com/haveqqq/pr-sync/internal/testsupport"
)

// swapGH installs a fake gh for the duration of one test.
func swapGH(t *testing.T, fn func(args ...string) ([]byte, error)) {
	t.Helper()
	old := ghRunner
	ghRunner = testsupport.RunnerFunc(func(_ context.Context, args ...string) ([]byte, error) {
		return fn(args...)
	})
	t.Cleanup(func() { ghRunner = old })
}

func prViewJSON(author, state, base, head, headOwner string) string {
	return fmt.Sprintf(`{"number":7,"title":"fixture pr","state":%q,"author":{"login":%q},
		"baseRefName":%q,"headRefName":%q,"headRepositoryOwner":{"login":%q}}`,
		state, author, base, head, headOwner)
}

// simpleGH answers the two commands rebase needs.
func simpleGH(detail string) func(args ...string) ([]byte, error) {
	return func(args ...string) ([]byte, error) {
		switch {
		case len(args) >= 2 && args[0] == "api" && args[1] == "user":
			return []byte("tester\n"), nil
		case len(args) >= 2 && args[0] == "pr" && args[1] == "view":
			return []byte(detail), nil
		}
		return nil, fmt.Errorf("unexpected gh call %v", args)
	}
}

func fixtureRefArg() string { return testsupport.Slug() + "#7" }

func TestRunRebaseExitsThreeOnConflict(t *testing.T) {
	repo := testsupport.NewRepo(t, true)
	beforeRemote := repo.RemoteFeature(t)
	swapGH(t, simpleGH(prViewJSON("tester", "OPEN", "main", "feature", "tester")))

	var out, errOut bytes.Buffer
	code := run([]string{"rebase", fixtureRefArg(), "--repo", repo.Work, "--yes"}, &out, &errOut)
	if code != exitConflict {
		t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitConflict, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "conflict: conflict.txt") {
		t.Fatalf("stderr did not list the conflicted file:\n%s", errOut.String())
	}
	if got := repo.FileContent(t, "conflict.txt"); got != "feature version\n" {
		t.Fatalf("worktree not restored, conflict.txt = %q", got)
	}
	if got := repo.RemoteFeature(t); got != beforeRemote {
		t.Fatalf("remote changed after a conflicted rebase")
	}
}

func TestRunRebaseExitsZeroOnSuccess(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	swapGH(t, simpleGH(prViewJSON("tester", "OPEN", "main", "feature", "tester")))

	var out, errOut bytes.Buffer
	code := run([]string{"rebase", fixtureRefArg(), "--repo", repo.Work, "--yes"}, &out, &errOut)
	if code != exitOK {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "git push --force-with-lease origin feature") {
		t.Fatalf("push step missing:\n%s", out.String())
	}
	if got, want := repo.RemoteFeature(t), repo.Commit(t, "feature"); got != want {
		t.Fatalf("remote = %s, local = %s", got, want)
	}
}

func TestRunRebaseRefusesDirtyTree(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	repo.WriteFile(t, "base.txt", "dirty\n")
	swapGH(t, simpleGH(prViewJSON("tester", "OPEN", "main", "feature", "tester")))

	var out, errOut bytes.Buffer
	code := run([]string{"rebase", fixtureRefArg(), "--repo", repo.Work, "--yes"}, &out, &errOut)
	if code != exitFailed {
		t.Fatalf("exit code = %d, want 1\n%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "dirty") {
		t.Fatalf("stderr = %s", errOut.String())
	}
}

func TestRunRebaseDryRunTouchesNothing(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	before := repo.RemoteFeature(t)
	swapGH(t, simpleGH(prViewJSON("tester", "OPEN", "main", "feature", "tester")))

	var out, errOut bytes.Buffer
	code := run([]string{"rebase", fixtureRefArg(), "--repo", repo.Work, "--dry-run"}, &out, &errOut)
	if code != exitOK {
		t.Fatalf("exit code = %d, want 0\n%s", code, errOut.String())
	}
	if got := repo.RemoteFeature(t); got != before {
		t.Fatalf("dry run pushed")
	}
	if !strings.Contains(out.String(), "git rebase origin/main") {
		t.Fatalf("dry run did not show the rebase:\n%s", out.String())
	}
}

func TestRunUsageErrors(t *testing.T) {
	cases := [][]string{
		{},
		{"nope"},
		{"rebase"},
		{"checkout"},
		{"checkout", "not-a-ref"},
		{"rebase", "not-a-ref"},
		{"status", "extra"},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != exitUsage {
			t.Errorf("run(%v) = %d, want %d", args, code, exitUsage)
		}
	}
}

// statusGH answers a full status run: search plus one pr view per number.
func statusGH(t *testing.T, prs []string) func(args ...string) ([]byte, error) {
	t.Helper()
	return func(args ...string) ([]byte, error) {
		switch {
		case len(args) > 1 && args[0] == "search":
			items := make([]string, len(prs))
			for i, n := range prs {
				items[i] = fmt.Sprintf(`{"number":%s,"title":"pr %s 中文标题很长很长很长很长很长很长很长很长","url":"https://example/%s",
					"updatedAt":"2026-12-12T10:00:0%sZ","repository":{"nameWithOwner":"acme/widget"}}`, n, n, n, n)
			}
			return []byte("[" + strings.Join(items, ",") + "]"), nil
		case len(args) > 2 && args[0] == "pr" && args[1] == "view":
			switch args[2] {
			case "1":
				return []byte(`{"number":1,"title":"pr 1 中文标题很长很长很长很长很长很长很长很长","url":"u","updatedAt":"2026-12-12T10:00:01Z",
					"baseRefName":"main","headRefName":"b1","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN",
					"reviewDecision":"REVIEW_REQUIRED","statusCheckRollup":[{"__typename":"CheckRun","status":"COMPLETED","conclusion":"SUCCESS"}],
					"author":{"login":"me"},"headRepositoryOwner":{"login":"me"}}`), nil
			case "2":
				return []byte(`{"number":2,"title":"pr 2","url":"u","updatedAt":"2026-12-12T10:00:02Z",
					"baseRefName":"main","headRefName":"b2","mergeable":"CONFLICTING","mergeStateStatus":"DIRTY",
					"reviewDecision":"","statusCheckRollup":null,
					"author":{"login":"me"},"headRepositoryOwner":{"login":"me"}}`), nil
			}
			return nil, fmt.Errorf("boom for %s", args[2])
		case len(args) > 1 && args[0] == "api" && strings.Contains(args[1], "/compare/"):
			return []byte(`{"ahead_by":1,"behind_by":3}`), nil
		}
		return nil, fmt.Errorf("unexpected gh call %v", args)
	}
}

func TestRunStatusTable(t *testing.T) {
	swapGH(t, statusGH(t, []string{"1", "2", "3"}))
	var out, errOut bytes.Buffer
	if code := run([]string{"status", "--no-color"}, &out, &errOut); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{"REF", "TITLE", "CONFLICT", "CI", "REVIEW", "BEHIND", "UPDATED",
		"widget#2", "CONFLICT", "widget#1", "3 open PRs:", "could not be fully checked", "widget#3"} {
		if !strings.Contains(text, want) {
			t.Fatalf("table missing %q:\n%s", want, text)
		}
	}
	// Conflict row must sort above the healthy one.
	if strings.Index(text, "widget#2") > strings.Index(text, "widget#1") {
		t.Fatalf("conflicting PR did not sort first:\n%s", text)
	}
	// The CJK title is clipped to the title column, not run over the table.
	if strings.Contains(text, "很长很长很长很长很长很长很长很长") {
		t.Fatalf("title was not truncated:\n%s", text)
	}
	if strings.Contains(text, "\x1b[") {
		t.Fatalf("--no-color still emitted ANSI:\n%s", text)
	}
}

func TestRunStatusJSON(t *testing.T) {
	swapGH(t, statusGH(t, []string{"1", "2", "3"}))
	var out, errOut bytes.Buffer
	if code := run([]string{"status", "--json"}, &out, &errOut); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}
	var got struct {
		PRs []struct {
			Ref      string `json:"ref"`
			Conflict string `json:"conflict"`
			Behind   int    `json:"behind"`
		} `json:"prs"`
		Errors []struct {
			Ref   string `json:"ref"`
			Error string `json:"error"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if len(got.PRs) != 3 {
		t.Fatalf("prs = %d", len(got.PRs))
	}
	if got.PRs[0].Ref != "acme/widget#2" || got.PRs[0].Conflict != "conflict" {
		t.Fatalf("first row = %+v", got.PRs[0])
	}
	if len(got.Errors) != 1 || !strings.Contains(got.Errors[0].Error, "boom") {
		t.Fatalf("errors = %+v", got.Errors)
	}
}

func TestRunSyncForkDefaultsToDryRun(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	swapGH(t, func(args ...string) ([]byte, error) {
		if len(args) > 1 && args[0] == "api" && args[1] == "repos/"+testsupport.Slug() {
			return []byte(`{"name":"testrepo","default_branch":"main","fork":false,"owner":{"login":"testowner"}}`), nil
		}
		return nil, fmt.Errorf("unexpected gh call %v", args)
	})
	var out, errOut bytes.Buffer
	code := run([]string{"sync-fork", "--repo", repo.Work}, &out, &errOut)
	if code != exitFailed {
		t.Fatalf("non-fork should fail, got %d\n%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "not a fork") {
		t.Fatalf("stderr = %s", errOut.String())
	}
}

// checkoutFixture clones the fixture repo under the name checkout searches for
// and publishes the PR head ref.
func checkoutFixture(t *testing.T) (root string, clone string, repo *testsupport.Repo) {
	t.Helper()
	repo = testsupport.NewRepo(t, false)
	root = t.TempDir()
	clone = filepath.Join(root, testsupport.GitHubRepo)
	repo.AddClone(t, clone)
	repo.AddPRRef(t, 1, repo.RemoteFeature(t))
	return root, clone, repo
}

func TestRunCheckoutJSON(t *testing.T) {
	root, clone, repo := checkoutFixture(t)
	var out, errOut bytes.Buffer
	code := run([]string{"checkout", testsupport.Slug() + "#1", "--repos-root", root, "--json"}, &out, &errOut)
	if code != exitOK {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	var res core.CheckoutResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode %q: %v", out.String(), err)
	}
	if got, want := res.HeadSHA, repo.RemoteFeature(t); got != want {
		t.Errorf("head_sha = %q, want %q", got, want)
	}
	if res.Branch != "pr-1" {
		t.Errorf("branch = %q, want pr-1", res.Branch)
	}
	if res.Remote != "origin" {
		t.Errorf("remote = %q, want origin", res.Remote)
	}
	if !strings.EqualFold(filepath.ToSlash(filepath.Clean(res.RepoPath)), filepath.ToSlash(filepath.Clean(clone))) {
		t.Errorf("repo_path = %q, want %q", res.RepoPath, clone)
	}
	// The JSON mode must keep stdout parseable: no human lines around it.
	var raw map[string]any
	if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
		t.Fatalf("stdout is not pure JSON: %v\n%s", err, out.String())
	}
	for _, key := range []string{"repo_path", "branch", "head_sha", "remote"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("json missing %q: %v", key, raw)
		}
	}
	if len(raw) != 4 {
		t.Errorf("json has %d fields, want exactly 4: %v", len(raw), raw)
	}
}

func TestRunCheckoutRefusesDirtyTreeAndMissingClone(t *testing.T) {
	_, clone, _ := checkoutFixture(t)
	if err := os.WriteFile(filepath.Join(clone, "base.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"checkout", testsupport.Slug() + "#1", "--path", clone}, &out, &errOut); code != exitFailed {
		t.Fatalf("dirty tree: exit code = %d, want 1\nstderr:\n%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "dirty") {
		t.Fatalf("stderr = %s", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	empty := filepath.Join(t.TempDir(), "empty")
	if code := run([]string{"checkout", testsupport.Slug() + "#1", "--repos-root", empty}, &out, &errOut); code != exitFailed {
		t.Fatalf("missing clone: exit code = %d, want 1\nstderr:\n%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "no local clone") || !strings.Contains(errOut.String(), empty) {
		t.Fatalf("stderr does not report the search root: %s", errOut.String())
	}
}

func TestReposRootsPrefersFlagThenConfigThenDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"repos_root":"D:/clones"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := configPath
	configPath = path
	t.Cleanup(func() { configPath = old })

	var errOut bytes.Buffer
	if got := reposRoots(nil, &errOut); len(got) != 1 || got[0] != "D:/clones" {
		t.Errorf("reposRoots(nil) = %v, want the config root", got)
	}
	if got := reposRoots(stringList{"D:/flag"}, &errOut); len(got) != 1 || got[0] != "D:/flag" {
		t.Errorf("reposRoots(flag) = %v, want the flag root", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := reposRoots(nil, &errOut); len(got) != 1 || got[0] != core.DefaultReposRoot {
		t.Errorf("reposRoots without config = %v, want %s", got, core.DefaultReposRoot)
	}
}

func TestUsageMentionsCheckout(t *testing.T) {
	if !strings.Contains(usage, "pr-sync checkout") {
		t.Fatalf("usage does not list the checkout command:\n%s", usage)
	}
}

func TestDisplayWidthAndTruncate(t *testing.T) {
	if got := displayWidth("abc"); got != 3 {
		t.Errorf("displayWidth(abc) = %d", got)
	}
	if got := displayWidth("中文"); got != 4 {
		t.Errorf("displayWidth(中文) = %d", got)
	}
	if got := truncate("中文中文中文", 5); displayWidth(got) > 5 {
		t.Errorf("truncate overflowed: %q (%d)", got, displayWidth(got))
	}
	if got := truncate("short", 10); got != "short" {
		t.Errorf("truncate(short) = %q", got)
	}
	if got := truncate("a\nb", 10); got != "a b" {
		t.Errorf("newlines not flattened: %q", got)
	}
	if got := pad("ab", 4); got != "ab  " {
		t.Errorf("pad = %q", got)
	}
	if got := pad("abcdef", 4); got != "abcdef" {
		t.Errorf("pad should not clip: %q", got)
	}
}

func TestRenderTableHandlesFailedRows(t *testing.T) {
	coll := core.Collection{Rows: []core.Row{{
		Ref: core.Ref{Owner: "o", Repo: "r", Number: 9}, Repo: "o/r", Number: 9,
		Title: "t", Conflict: core.ConflictUnknown, CI: core.CIUnknown,
		Review: core.ReviewUnknown, Behind: -1, Error: "gh exploded",
	}}, Errors: []core.RowError{{Ref: "o/r#9", Error: "gh exploded"}}}
	var out bytes.Buffer
	renderTable(&out, coll, false)
	text := out.String()
	if !strings.Contains(text, "gh exploded") || !strings.Contains(text, "?") {
		t.Fatalf("failed row not marked:\n%s", text)
	}
}

func TestRunStatusTableShowsWaitingAndActivity(t *testing.T) {
	swapGH(t, statusGH(t, []string{"1", "2", "3"}))
	var out, errOut bytes.Buffer
	if code := run([]string{"status", "--no-color"}, &out, &errOut); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{"WAITING", "LAST", "maintainer", "you"} {
		if !strings.Contains(text, want) {
			t.Fatalf("table missing %q:\n%s", want, text)
		}
	}
	// No activity could be fetched in this fixture, so the column stays "-".
	if !strings.Contains(text, "-") {
		t.Fatalf("activity column not rendered:\n%s", text)
	}
}

func TestRunStatusFilterAndSort(t *testing.T) {
	swapGH(t, statusGH(t, []string{"1", "2", "3"}))
	var out, errOut bytes.Buffer
	if code := run([]string{"status", "--no-color", "--filter", "conflict"}, &out, &errOut); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, "widget#2") || strings.Contains(text, "widget#1") {
		t.Fatalf("filter kept the wrong rows:\n%s", text)
	}
	if !strings.Contains(text, "1 open PR:") {
		t.Fatalf("summary should describe the filtered rows:\n%s", text)
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"status", "--no-color", "--sort", "number", "--desc"}, &out, &errOut); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}
	text = out.String()
	if !(strings.Index(text, "widget#3") < strings.Index(text, "widget#2") && strings.Index(text, "widget#2") < strings.Index(text, "widget#1")) {
		t.Fatalf("sort did not apply:\n%s", text)
	}

	// Bad values are usage errors, not crashes.
	for _, args := range [][]string{
		{"status", "--filter", "nope"},
		{"status", "--sort", "nope"},
	} {
		var o, e bytes.Buffer
		if code := run(args, &o, &e); code != exitUsage {
			t.Errorf("run(%v) = %d, want %d", args, code, exitUsage)
		}
	}
}

func TestRunStatusDirtyRollupKeepsRendering(t *testing.T) {
	swapGH(t, func(args ...string) ([]byte, error) {
		switch {
		case len(args) > 1 && args[0] == "search":
			return []byte(`[{"number":1,"title":"dirty","url":"u","updatedAt":"2026-12-12T10:00:00Z","repository":{"nameWithOwner":"acme/widget"}}]`), nil
		case len(args) > 2 && args[0] == "pr" && args[1] == "view":
			// No name on one check, null conclusion on another, no detailsUrl at all.
			return []byte(`{"number":1,"title":"dirty","url":"u","updatedAt":"2026-12-12T10:00:00Z",
				"baseRefName":"main","headRefName":"b1","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN",
				"reviewDecision":"","statusCheckRollup":[
					{"__typename":"CheckRun","status":"COMPLETED","conclusion":null},
					{"__typename":"CheckRun","status":"COMPLETED","conclusion":"FAILURE"},
					{"__typename":"StatusContext","state":"FAILURE","targetUrl":"https://vercel.com/git/authorize?team=x"}
				],
				"author":{"login":"me"},"headRepositoryOwner":{"login":"me"}}`), nil
		case len(args) > 1 && args[0] == "api" && strings.Contains(args[1], "/compare/"):
			return []byte(`{"ahead_by":1,"behind_by":2}`), nil
		}
		return nil, fmt.Errorf("unexpected gh call %v", args)
	})
	var out, errOut bytes.Buffer
	if code := run([]string{"status", "--no-color"}, &out, &errOut); code != exitOK {
		t.Fatalf("exit code = %d\n%s", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, "widget#1") || !strings.Contains(text, "FAIL") && !strings.Contains(text, "fail") {
		t.Fatalf("dirty row did not render:\n%s", text)
	}
	if !strings.Contains(text, "2") { // behind count still shown
		t.Fatalf("behind missing:\n%s", text)
	}

	var jsonOut bytes.Buffer
	errOut.Reset()
	if code := run([]string{"status", "--json"}, &jsonOut, &errOut); code != exitOK {
		t.Fatalf("json exit code = %d\n%s", code, errOut.String())
	}
	var got struct {
		PRs []struct {
			CI           string `json:"ci"`
			Risk         string `json:"risk"`
			WaitingOn    string `json:"waiting_on"`
			FailedChecks []struct {
				Name string `json:"name"`
			} `json:"failed_checks"`
		} `json:"prs"`
	}
	if err := json.Unmarshal(jsonOut.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jsonOut.String())
	}
	if len(got.PRs) != 1 || got.PRs[0].CI != "failing" || got.PRs[0].WaitingOn != "author" {
		t.Fatalf("json row = %+v", got.PRs)
	}
}
