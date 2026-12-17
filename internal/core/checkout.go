package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// DefaultReposRoot is where checkout looks for clones when --path, --repos-root
// and the config file all stay silent.
const DefaultReposRoot = "D:/github"

// PRBranchName is the local branch a checkout of PR n lands on. The same name
// is reused for every PR of the repository, per-PR only in its number.
func PRBranchName(n int) string { return fmt.Sprintf("pr-%d", n) }

// CheckoutResult is the stable `pr-sync checkout --json` payload. head_sha is
// the full commit id; the text output prints it abbreviated.
type CheckoutResult struct {
	RepoPath string `json:"repo_path"`
	Branch   string `json:"branch"`
	HeadSHA  string `json:"head_sha"`
	Remote   string `json:"remote"`
}

// Config is pr-sync's optional JSON config file.
type Config struct {
	// ReposRoot is the directory scanned for clones when --repos-root is not
	// given on the command line.
	ReposRoot string `json:"repos_root"`
}

// DefaultConfigPath is <user config dir>/pr-sync/config.json.
func DefaultConfigPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "pr-sync", "config.json")
}

// LoadConfig reads path. A missing file is an empty config, not an error: the
// config is optional.
func LoadConfig(path string) (Config, error) {
	if path == "" {
		return Config{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("read %s: %w", path, err)
	}
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return c, nil
}

// LocateError reports that zero or several clones matched, so the caller can
// print the roots it searched and ask for --path.
type LocateError struct {
	Ref   Ref
	Roots []string
	// Found holds the matches; empty means nothing was found.
	Found []string
}

func (e *LocateError) Error() string {
	roots := strings.Join(e.Roots, ", ")
	if len(e.Found) == 0 {
		return fmt.Sprintf("no local clone of %s under %s; pass --path DIR or set repos_root in %s",
			e.Ref.Slug(), roots, DefaultConfigPath())
	}
	return fmt.Sprintf("%d clones of %s found under %s: pass --path DIR to pick one\n  %s",
		len(e.Found), e.Ref.Slug(), roots, strings.Join(e.Found, "\n  "))
}

// DirtyWorktreeError refuses to switch branches over local changes: pr-sync
// never stashes them on the operator's behalf.
type DirtyWorktreeError struct {
	Path    string
	Changes int
}

func (e *DirtyWorktreeError) Error() string {
	return fmt.Sprintf("working tree in %s is dirty (%d changed path(s)); commit or stash them yourself, then re-run (pr-sync never stashes for you)",
		e.Path, e.Changes)
}

// LocateRepo finds the clone of ref's repository. Explicit roots are read one
// level deep; a directory counts when its name matches ref.Repo
// case-insensitively and it holds a .git entry. Two matches are an error, not a
// guess.
func LocateRepo(ref Ref, roots []string) (string, error) {
	if len(roots) == 0 {
		roots = []string{DefaultReposRoot}
	}
	var found []string
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue // a missing root is reported in the error, not skipped silently
		}
		for _, e := range entries {
			if !e.IsDir() || !strings.EqualFold(e.Name(), ref.Repo) {
				continue
			}
			p := filepath.Join(root, e.Name())
			if !isGitRepo(p) {
				continue
			}
			found = append(found, p)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", &LocateError{Ref: ref, Roots: roots}
	}
	return "", &LocateError{Ref: ref, Roots: roots, Found: found}
}

// isGitRepo reports whether dir holds a .git entry (a clone or a linked
// worktree — both can be checked out).
func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// Checkout is `pr-sync checkout`: locate the clone, fetch the PR head from the
// remote and switch to a local pr-<n> branch. It never stashes, never resolves
// conflicts and never pushes.
type Checkout struct {
	Out   io.Writer
	Roots []string // scanned when Path is empty
	Path  string   // explicit clone; wins over Roots
}

func (c *Checkout) printf(format string, args ...any) {
	fmt.Fprintf(c.Out, format, args...)
}

// gitAt binds a git runner to the located clone.
func gitAt(dir string) Runner { return ExecRunner{Name: "git", Dir: dir} }

// probe runs a read-only git query.
func probe(ctx context.Context, r Runner, args ...string) (string, error) {
	out, err := r.Out(ctx, args...)
	return strings.TrimSpace(string(out)), err
}

// Run performs the checkout and returns the stable result.
func (c *Checkout) Run(ctx context.Context, ref Ref) (CheckoutResult, error) {
	path := c.Path
	if path == "" {
		found, err := LocateRepo(ref, c.Roots)
		if err != nil {
			return CheckoutResult{}, err
		}
		path = found
	}
	g := gitAt(path)

	top, err := probe(ctx, g, "rev-parse", "--show-toplevel")
	if err != nil {
		return CheckoutResult{}, fmt.Errorf("%s is not a git worktree: %w", path, err)
	}
	c.printf("repo:   %s\n", top)

	status, err := probe(ctx, g, "status", "--porcelain")
	if err != nil {
		return CheckoutResult{}, fmt.Errorf("git status in %s: %w", top, err)
	}
	if status != "" {
		return CheckoutResult{}, &DirtyWorktreeError{Path: top, Changes: strings.Count(status, "\n") + 1}
	}

	remote, err := c.fetchPRHead(ctx, g, ref, top)
	if err != nil {
		return CheckoutResult{}, err
	}

	branch := PRBranchName(ref.Number)
	c.printf("$ git checkout -B %s FETCH_HEAD\n", branch)
	// -B updates an existing pr-<n> instead of failing on a duplicate name.
	if _, err := g.Out(ctx, "checkout", "-B", branch, "FETCH_HEAD"); err != nil {
		return CheckoutResult{}, fmt.Errorf("checkout %s in %s: %w", branch, top, err)
	}

	head, err := probe(ctx, g, "rev-parse", "HEAD")
	if err != nil {
		return CheckoutResult{}, fmt.Errorf("rev-parse HEAD in %s: %w", top, err)
	}
	short, err := probe(ctx, g, "rev-parse", "--short", "HEAD")
	if err != nil || short == "" {
		short = head
		if len(short) > 7 {
			short = short[:7]
		}
	}

	c.printf("branch: %s\nhead:   %s (%s)\n", branch, short, remote)
	c.printf("next:   pr-sync rebase %s --repo %s   # when it conflicts with its base\n", ref, top)
	return CheckoutResult{RepoPath: top, Branch: branch, HeadSHA: head, Remote: remote}, nil
}

// fetchPRHead fetches refs/pull/<n>/head, origin first and upstream second (a
// fork clone keeps the PR refs upstream). Failures keep the git stderr.
func (c *Checkout) fetchPRHead(ctx context.Context, g Runner, ref Ref, top string) (string, error) {
	spec := fmt.Sprintf("refs/pull/%d/head", ref.Number)
	var tried []string
	for _, remote := range []string{"origin", "upstream"} {
		if _, err := probe(ctx, g, "config", "--get", "remote."+remote+".url"); err != nil {
			continue // remote not configured
		}
		c.printf("$ git fetch --no-tags %s %s\n", remote, spec)
		if _, err := g.Out(ctx, "fetch", "--no-tags", remote, spec); err != nil {
			tried = append(tried, fmt.Sprintf("%s: %v", remote, err))
			continue
		}
		return remote, nil
	}
	if len(tried) == 0 {
		return "", fmt.Errorf("no origin or upstream remote in %s, cannot fetch %s", top, spec)
	}
	return "", fmt.Errorf("cannot fetch %s in %s:\n  %s", spec, top, strings.Join(tried, "\n  "))
}
