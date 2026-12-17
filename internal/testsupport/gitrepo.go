// Package testsupport builds throwaway git repositories and fake gh runners
// for tests. It is imported only by _test files, so it never ships in the
// pr-sync binary.
package testsupport

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Repo is a temporary git fixture:
//
//	Bare    bare repo standing in for GitHub (origin)
//	Work    clone of Bare, checked out on "feature"
//	base    "main": commit A, then commit B
//	feature "feature": commit F branched off A
//
// With conflict=false the B and F commits touch different files, so the rebase
// is clean. With conflict=true both edit the same line of "conflict.txt".
type Repo struct {
	Root     string
	Bare     string
	Work     string
	CommitA  string
	CommitB  string
	CommitF  string
	Conflict bool
}

// GitHubOwner/GitHubRepo are the fake identity the fixture's origin URL uses.
const (
	GitHubOwner = "testowner"
	GitHubRepo  = "testrepo"
)

// Slug is the "owner/repo" the fixture pretends to be.
func Slug() string { return GitHubOwner + "/" + GitHubRepo }

// NewRepo builds a bare remote plus a work clone whose origin URL looks like
// GitHub but is rewritten to the local bare repo via url.*.insteadOf. Nothing
// this fixture pushes can reach the network.
func NewRepo(t *testing.T, conflict bool) *Repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	r := &Repo{
		Root:     root,
		Bare:     filepath.Join(root, "remote.git"),
		Work:     filepath.Join(root, "work"),
		Conflict: conflict,
	}
	seed := filepath.Join(root, "seed")

	r.gitIn(t, root, "init", "-q", "--bare", r.Bare)
	r.gitIn(t, root, "init", "-q", "-b", "main", seed)
	r.gitIn(t, seed, "config", "core.autocrlf", "false")
	r.gitIn(t, seed, "config", "user.email", "tester@example.com")
	r.gitIn(t, seed, "config", "user.name", "tester")

	r.write(t, filepath.Join(seed, "conflict.txt"), "shared line\n")
	r.write(t, filepath.Join(seed, "base.txt"), "base\n")
	r.CommitA = r.commit(t, seed, "base commit")

	r.gitIn(t, seed, "checkout", "-q", "-b", "feature")
	if conflict {
		r.write(t, filepath.Join(seed, "conflict.txt"), "feature version\n")
	} else {
		r.write(t, filepath.Join(seed, "feature.txt"), "feature work\n")
	}
	r.CommitF = r.commit(t, seed, "feature commit")

	r.gitIn(t, seed, "checkout", "-q", "main")
	if conflict {
		r.write(t, filepath.Join(seed, "conflict.txt"), "main version\n")
	} else {
		r.write(t, filepath.Join(seed, "main.txt"), "main work\n")
	}
	r.CommitB = r.commit(t, seed, "main moved on")

	r.gitIn(t, seed, "remote", "add", "origin", fileURL(r.Bare))
	r.gitIn(t, seed, "push", "-q", "origin", "main", "feature")

	// Clone with autocrlf off so the checkout matches the blobs byte for byte
	// (this machine has core.autocrlf=true globally).
	r.gitIn(t, root, "-c", "core.autocrlf=false", "clone", "-q", "-b", "feature", fileURL(r.Bare), r.Work)
	r.gitIn(t, r.Work, "config", "core.autocrlf", "false")
	r.gitIn(t, r.Work, "config", "user.email", "tester@example.com")
	r.gitIn(t, r.Work, "config", "user.name", "tester")
	// Pretend to be GitHub, then rewrite that URL back to the local bare repo.
	ghURL := "https://github.com/" + Slug() + ".git"
	r.gitIn(t, r.Work, "remote", "set-url", "origin", ghURL)
	r.gitIn(t, r.Work, "config", "url."+fileURL(r.Bare)+".insteadOf", ghURL)
	return r
}

// Commit resolves a ref in the work clone.
func (r *Repo) Commit(t *testing.T, ref string) string {
	t.Helper()
	return strings.TrimSpace(r.Git(t, "rev-parse", ref))
}

// Git runs git in the work clone.
func (r *Repo) Git(t *testing.T, args ...string) string {
	t.Helper()
	return r.gitIn(t, r.Work, args...)
}

// GitIn runs git in dir.
func (r *Repo) GitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return r.gitIn(t, dir, args...)
}

// RemoteFeature is the sha of origin's feature branch, read from the bare repo.
func (r *Repo) RemoteFeature(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(r.gitIn(t, r.Bare, "rev-parse", "refs/heads/feature"))
}

// FileContent reads a file in the work clone.
func (r *Repo) FileContent(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.Work, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

// WriteFile replaces a file in the work clone.
func (r *Repo) WriteFile(t *testing.T, name, content string) {
	t.Helper()
	r.write(t, filepath.Join(r.Work, name), content)
}

func (r *Repo) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func (r *Repo) commit(t *testing.T, dir, msg string) string {
	t.Helper()
	r.gitIn(t, dir, "add", "-A")
	r.gitIn(t, dir, "commit", "-q", "-m", msg)
	return strings.TrimSpace(r.gitIn(t, dir, "rev-parse", "HEAD"))
}

func (r *Repo) gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=tester", "GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=tester", "GIT_COMMITTER_EMAIL=tester@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s (in %s): %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return string(out)
}

// BareGit runs git inside the bare remote and returns its output.
func (r *Repo) BareGit(t *testing.T, args ...string) string {
	t.Helper()
	return strings.TrimSpace(r.gitIn(t, r.Bare, args...))
}

// FileURL renders a path as a file:// URL git accepts on Windows and POSIX.
func FileURL(path string) string {
	return fileURL(path)
}

func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}

// RunnerFunc adapts a function to the core.Runner interface.
type RunnerFunc func(ctx context.Context, args ...string) ([]byte, error)

// Out implements core.Runner.
func (f RunnerFunc) Out(ctx context.Context, args ...string) ([]byte, error) { return f(ctx, args...) }

// AddClone clones Bare into dir and shapes the clone like GitHub: its origin
// URL is the fake GitHub slug, rewritten back to Bare with url.*.insteadOf, so
// a `git fetch origin refs/pull/...` reaches the local remote and nothing else.
func (r *Repo) AddClone(t *testing.T, dir string) {
	t.Helper()
	r.gitIn(t, filepath.Dir(dir), "-c", "core.autocrlf=false", "clone", "-q", "-b", "feature", fileURL(r.Bare), dir)
	r.gitIn(t, dir, "config", "core.autocrlf", "false")
	r.gitIn(t, dir, "config", "user.email", "tester@example.com")
	r.gitIn(t, dir, "config", "user.name", "tester")
	ghURL := "https://github.com/" + Slug() + ".git"
	r.gitIn(t, dir, "remote", "set-url", "origin", ghURL)
	r.gitIn(t, dir, "config", "url."+fileURL(r.Bare)+".insteadOf", ghURL)
}

// AddPRRef publishes sha on Bare as refs/pull/<n>/head, the ref GitHub exposes
// for a pull request head.
func (r *Repo) AddPRRef(t *testing.T, n int, sha string) {
	t.Helper()
	r.gitIn(t, r.Bare, "update-ref", fmt.Sprintf("refs/pull/%d/head", n), sha)
}
