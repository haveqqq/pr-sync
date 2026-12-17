package core_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haveqqq/pr-sync/internal/core"
	"github.com/haveqqq/pr-sync/internal/testsupport"
)

// cloneFixture is the layout `pr-sync checkout` expects: a scan root holding a
// clone named after the repository, plus refs/pull/1/head in the bare remote.
type cloneFixture struct {
	*testsupport.Repo
	Root  string // --repos-root
	Clone string // Root/testrepo
}

func newCloneFixture(t *testing.T) *cloneFixture {
	t.Helper()
	repo := testsupport.NewRepo(t, false)
	root := t.TempDir()
	clone := filepath.Join(root, testsupport.GitHubRepo)
	repo.AddClone(t, clone)
	repo.AddPRRef(t, 1, repo.RemoteFeature(t))
	return &cloneFixture{Repo: repo, Root: root, Clone: clone}
}

func checkoutRef(n int) core.Ref {
	return core.Ref{Owner: testsupport.GitHubOwner, Repo: testsupport.GitHubRepo, Number: n}
}

func newCheckout(t *testing.T, roots []string, path string) (*core.Checkout, *bytes.Buffer) {
	t.Helper()
	out := &bytes.Buffer{}
	return &core.Checkout{Out: out, Roots: roots, Path: path}, out
}

// samePath compares two paths the way the OS does: case-insensitively on
// Windows, after normalising separators.
func samePath(a, b string) bool {
	return strings.EqualFold(filepath.ToSlash(filepath.Clean(a)), filepath.ToSlash(filepath.Clean(b)))
}

// writeFile and readFile touch the fixture clone directly (testsupport's
// helpers act on Repo.Work, which checkout never looks at).
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// gitOf trims a git query run inside dir.
func gitOf(t *testing.T, r *testsupport.Repo, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(r.GitIn(t, dir, args...))
}

func TestCheckoutFetchesPRHead(t *testing.T) {
	f := newCloneFixture(t)
	c, out := newCheckout(t, []string{f.Root}, "")

	res, err := c.Run(context.Background(), checkoutRef(1))
	if err != nil {
		t.Fatalf("checkout: %v\noutput:\n%s", err, out.String())
	}
	want := f.RemoteFeature(t)
	if res.HeadSHA != want {
		t.Errorf("HeadSHA = %q, want %q", res.HeadSHA, want)
	}
	if res.Branch != "pr-1" {
		t.Errorf("Branch = %q, want pr-1", res.Branch)
	}
	if res.Remote != "origin" {
		t.Errorf("Remote = %q, want origin", res.Remote)
	}
	if !samePath(res.RepoPath, f.Clone) {
		t.Errorf("RepoPath = %q, want %q", res.RepoPath, f.Clone)
	}
	if got := gitOf(t, f.Repo, f.Clone, "rev-parse", "HEAD"); got != want {
		t.Errorf("worktree HEAD = %s, want %s", got, want)
	}
	if got := gitOf(t, f.Repo, f.Clone, "symbolic-ref", "--short", "HEAD"); got != "pr-1" {
		t.Errorf("checked out %q, want pr-1", got)
	}
	// Nothing may be pushed by a checkout.
	if got := gitOf(t, f.Repo, f.Clone, "for-each-ref", "--format=%(refname)", "refs/remotes/origin/pr-1"); got != "" {
		t.Errorf("checkout pushed a remote branch: %q", got)
	}
	for _, want := range []string{"repo:", "branch: pr-1", filepath.ToSlash(f.Clone), "next:   pr-sync rebase", want[:7]} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
}

// TestCheckoutUpdatesExistingBranch: a local pr-1 that already exists is
// moved to the fetched head instead of failing or being duplicated.
func TestCheckoutUpdatesExistingBranch(t *testing.T) {
	f := newCloneFixture(t)
	f.GitIn(t, f.Clone, "branch", "pr-1", "origin/main")
	if got := gitOf(t, f.Repo, f.Clone, "rev-parse", "pr-1"); got == f.RemoteFeature(t) {
		t.Fatal("fixture set up wrong: pr-1 already at the PR head")
	}
	c, out := newCheckout(t, []string{f.Root}, "")
	res, err := c.Run(context.Background(), checkoutRef(1))
	if err != nil {
		t.Fatalf("checkout: %v\noutput:\n%s", err, out.String())
	}
	if !samePath(res.RepoPath, f.Clone) {
		t.Errorf("RepoPath = %q, want %q", res.RepoPath, f.Clone)
	}
	if got, want := gitOf(t, f.Repo, f.Clone, "rev-parse", "pr-1"), f.RemoteFeature(t); got != want {
		t.Errorf("pr-1 = %s, want %s", got, want)
	}
	if got := gitOf(t, f.Repo, f.Clone, "for-each-ref", "--format=%(refname)", "refs/heads/pr-1"); got != "refs/heads/pr-1" {
		t.Errorf("pr-1 was duplicated: %q", got)
	}
}

// TestCheckoutRefusesDirtyWorktree: a dirty tree is refused, untouched, and
// never stashed on the operator's behalf.
func TestCheckoutRefusesDirtyWorktree(t *testing.T) {
	f := newCloneFixture(t)
	writeFile(t, filepath.Join(f.Clone, "base.txt"), "local edit\n")
	before := gitOf(t, f.Repo, f.Clone, "rev-parse", "HEAD")

	c, out := newCheckout(t, []string{f.Root}, "")
	_, err := c.Run(context.Background(), checkoutRef(1))
	if err == nil {
		t.Fatalf("dirty worktree was checked out\noutput:\n%s", out.String())
	}
	var dirty *core.DirtyWorktreeError
	if !errors.As(err, &dirty) {
		t.Fatalf("error = %v, want *core.DirtyWorktreeError", err)
	}
	if !strings.Contains(err.Error(), "dirty") || !strings.Contains(err.Error(), "stash") {
		t.Errorf("error does not explain the refusal: %v", err)
	}
	if got := readFile(t, filepath.Join(f.Clone, "base.txt")); got != "local edit\n" {
		t.Errorf("local edit was lost: %q", got)
	}
	if got := gitOf(t, f.Repo, f.Clone, "rev-parse", "HEAD"); got != before {
		t.Errorf("HEAD moved: %s -> %s", before, got)
	}
	if got := gitOf(t, f.Repo, f.Clone, "symbolic-ref", "--short", "HEAD"); got != "feature" {
		t.Errorf("switched branch anyway: %q", got)
	}
	if got := gitOf(t, f.Repo, f.Clone, "for-each-ref", "--format=%(refname)", "refs/heads/pr-1"); got != "" {
		t.Errorf("branch was created despite the refusal: %q", got)
	}
	if got := gitOf(t, f.Repo, f.Clone, "stash", "list"); got != "" {
		t.Errorf("pr-sync stashed the changes: %q", got)
	}
}

// TestCheckoutFallsBackToUpstream: when origin cannot serve the PR ref the
// same fetch is retried on upstream and the upstream name is reported.
func TestCheckoutFallsBackToUpstream(t *testing.T) {
	f := newCloneFixture(t)
	empty := filepath.Join(t.TempDir(), "empty.git")
	f.GitIn(t, filepath.Dir(empty), "init", "-q", "--bare", empty)
	f.GitIn(t, f.Clone, "remote", "rename", "origin", "upstream")
	f.GitIn(t, f.Clone, "remote", "add", "origin", testsupport.FileURL(empty))

	c, out := newCheckout(t, []string{f.Root}, "")
	res, err := c.Run(context.Background(), checkoutRef(1))
	if err != nil {
		t.Fatalf("checkout: %v\noutput:\n%s", err, out.String())
	}
	if res.Remote != "upstream" {
		t.Errorf("Remote = %q, want upstream", res.Remote)
	}
	if res.HeadSHA != f.RemoteFeature(t) {
		t.Errorf("HeadSHA = %q, want the PR head", res.HeadSHA)
	}
}

// TestCheckoutMissingPRRef keeps the git stderr in the error.
func TestCheckoutMissingPRRef(t *testing.T) {
	f := newCloneFixture(t)
	c, out := newCheckout(t, []string{f.Root}, "")
	_, err := c.Run(context.Background(), checkoutRef(999))
	if err == nil {
		t.Fatalf("missing refs/pull/999/head was fetched\noutput:\n%s", out.String())
	}
	msg := err.Error()
	if !strings.Contains(msg, "refs/pull/999/head") {
		t.Errorf("error does not name the ref: %v", err)
	}
	if !strings.Contains(msg, "origin") {
		t.Errorf("error does not name the remote tried: %v", err)
	}
	if !strings.Contains(strings.ToLower(msg), "remote ref") {
		t.Errorf("error dropped the git stderr: %v", err)
	}
	if got := gitOf(t, f.Repo, f.Clone, "for-each-ref", "--format=%(refname)", "refs/heads/pr-999"); got != "" {
		t.Errorf("branch created for a failed fetch: %q", got)
	}
}

// TestCheckoutExplicitPathSkipsTheScan: --path wins even when the roots hold
// nothing.
func TestCheckoutExplicitPathSkipsTheScan(t *testing.T) {
	f := newCloneFixture(t)
	c, out := newCheckout(t, []string{filepath.Join(t.TempDir(), "nowhere")}, f.Clone)
	res, err := c.Run(context.Background(), checkoutRef(1))
	if err != nil {
		t.Fatalf("checkout: %v\noutput:\n%s", err, out.String())
	}
	if !samePath(res.RepoPath, f.Clone) {
		t.Errorf("RepoPath = %q, want %q", res.RepoPath, f.Clone)
	}
}

func TestLocateRepoFindsCloneByNameCaseInsensitive(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "TestRepo")
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := core.LocateRepo(checkoutRef(1), []string{root})
	if err != nil {
		t.Fatalf("LocateRepo: %v", err)
	}
	if !samePath(got, dir) {
		t.Errorf("LocateRepo = %q, want %q", got, dir)
	}
}

func TestLocateRepoIgnoresNonGitDirectories(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, testsupport.GitHubRepo), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := core.LocateRepo(checkoutRef(1), []string{root}); err == nil {
		t.Fatal("a plain directory named after the repository was accepted")
	}
}

func TestLocateRepoAmbiguousWantsPath(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	dirs := []string{filepath.Join(rootA, testsupport.GitHubRepo), filepath.Join(rootB, testsupport.GitHubRepo)}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, err := core.LocateRepo(checkoutRef(1), []string{rootA, rootB})
	if err == nil {
		t.Fatal("two candidates did not fail")
	}
	var le *core.LocateError
	if !errors.As(err, &le) {
		t.Fatalf("error = %v, want *core.LocateError", err)
	}
	for _, want := range []string{"2", "--path", dirs[0], dirs[1]} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
}

func TestLocateRepoNotFoundListsRoots(t *testing.T) {
	root := filepath.Join(t.TempDir(), "empty")
	_, err := core.LocateRepo(checkoutRef(1), []string{root})
	if err == nil {
		t.Fatal("missing clone did not fail")
	}
	for _, want := range []string{"no local clone", "--path", root} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
}

func TestPRBranchName(t *testing.T) {
	cases := map[int]string{1: "pr-1", 7: "pr-7", 1234: "pr-1234"}
	for n, want := range cases {
		if got := core.PRBranchName(n); got != want {
			t.Errorf("PRBranchName(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg, err := core.LoadConfig(path)
	if err != nil {
		t.Fatalf("missing config: %v", err)
	}
	if cfg.ReposRoot != "" {
		t.Errorf("missing config gave repos_root %q", cfg.ReposRoot)
	}
	if err := os.WriteFile(path, []byte(`{"repos_root":"D:/clones"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = core.LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ReposRoot != "D:/clones" {
		t.Errorf("ReposRoot = %q, want D:/clones", cfg.ReposRoot)
	}
	if err := os.WriteFile(path, []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := core.LoadConfig(path); err == nil {
		t.Error("broken JSON did not fail")
	}
}
