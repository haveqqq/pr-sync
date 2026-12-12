package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrConflict marks a rebase that stopped on conflicts and was aborted.
var ErrConflict = errors.New("rebase conflict")

// ConflictError carries the files that conflicted. The working tree has
// already been restored with `git rebase --abort` when this is returned.
type ConflictError struct {
	Branch string
	Files  []string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("rebase of %s onto its base hit conflicts; aborted, nothing pushed", e.Branch)
}

func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

// ConfirmFunc asks the operator to approve an action. A nil ConfirmFunc means
// "non-interactive": actions that need consent are refused.
type ConfirmFunc func(prompt string) (bool, error)

// Rebaser performs `pr-sync rebase`.
type Rebaser struct {
	Git      Runner
	GH       Runner
	Out      io.Writer
	Me       string
	RepoPath string
	DryRun   bool
	Confirm  ConfirmFunc
}

func (r *Rebaser) printf(format string, args ...any) {
	fmt.Fprintf(r.Out, format, args...)
}

// cmd prints a Git command and runs it unless this is a dry run.
func (r *Rebaser) cmd(ctx context.Context, args ...string) ([]byte, error) {
	r.printf("$ git %s\n", strings.Join(args, " "))
	if r.DryRun {
		return nil, nil
	}
	return r.Git.Out(ctx, args...)
}

// probe runs a read-only Git query even in a dry run.
func (r *Rebaser) probe(ctx context.Context, args ...string) (string, error) {
	out, err := r.Git.Out(ctx, args...)
	return strings.TrimSpace(string(out)), err
}

type rebasePlan struct {
	base   string
	branch string
}

// Run rebases the PR branch onto its base and force-pushes with lease.
func (r *Rebaser) Run(ctx context.Context, ref Ref) error {
	plan, err := r.validate(ctx, ref)
	if err != nil {
		return err
	}

	if _, err := r.cmd(ctx, "fetch", "--no-tags", "origin", plan.base); err != nil {
		return fmt.Errorf("fetch origin %s: %w", plan.base, err)
	}

	// Fetch the PR branch too: this is where --force-with-lease gets the
	// expected remote value it compares against.
	if _, err := r.cmd(ctx, "fetch", "--no-tags", "origin", plan.branch); err != nil {
		return fmt.Errorf("fetch origin %s: %w", plan.branch, err)
	}
	if _, err := r.probe(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+plan.branch); err != nil {
		if _, err := r.cmd(ctx, "checkout", "-b", plan.branch, "--track", "origin/"+plan.branch); err != nil {
			return fmt.Errorf("create local branch %s from origin/%s: %w", plan.branch, plan.branch, err)
		}
	} else if cur, err := r.probe(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); err != nil || cur != plan.branch {
		if _, err := r.cmd(ctx, "checkout", plan.branch); err != nil {
			return fmt.Errorf("checkout %s: %w", plan.branch, err)
		}
	}

	if _, err := r.cmd(ctx, "rebase", "origin/"+plan.base); err != nil {
		if r.DryRun {
			return nil
		}
		return r.abortRebase(ctx, plan.branch, err)
	}

	if !r.DryRun {
		if r.Confirm == nil {
			return errors.New("refusing to push without --yes in a non-interactive environment")
		}
		ok, cerr := r.Confirm(fmt.Sprintf("force-with-lease push %s to origin?", plan.branch))
		if cerr != nil {
			return cerr
		}
		if !ok {
			return errors.New("aborted: push declined, local branch keeps the rebase")
		}
	}
	if _, err := r.cmd(ctx, "push", "--force-with-lease", "origin", plan.branch); err != nil {
		return fmt.Errorf("push --force-with-lease origin %s: %w", plan.branch, err)
	}
	if r.DryRun {
		r.printf("dry run: nothing above was executed\n")
		return nil
	}
	r.printf("done: %s rebased onto origin/%s and pushed\n", plan.branch, plan.base)
	return nil
}

// abortRebase restores the working tree and reports the conflicted files.
func (r *Rebaser) abortRebase(ctx context.Context, branch string, cause error) error {
	files := r.conflictFiles(ctx)
	if _, err := r.cmd(ctx, "rebase", "--abort"); err != nil {
		return fmt.Errorf("rebase failed (%v) and --abort failed: %w", cause, err)
	}
	return &ConflictError{Branch: branch, Files: files}
}

func (r *Rebaser) conflictFiles(ctx context.Context) []string {
	out, err := r.Git.Out(ctx, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var files []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			files = append(files, l)
		}
	}
	return files
}

// validate checks every precondition before anything is mutated.
func (r *Rebaser) validate(ctx context.Context, ref Ref) (rebasePlan, error) {
	d, err := r.prDetail(ctx, ref)
	if err != nil {
		return rebasePlan{}, err
	}
	if !r.DryRun && r.Confirm == nil {
		return rebasePlan{}, errors.New("refusing to run without --yes in a non-interactive environment")
	}
	if d.State != "" && d.State != "OPEN" {
		return rebasePlan{}, fmt.Errorf("%s is %s, not open", ref, d.State)
	}
	if r.Me != "" && !strings.EqualFold(d.Author.Login, r.Me) {
		return rebasePlan{}, fmt.Errorf("%s is authored by %q, not the current user %q", ref, d.Author.Login, r.Me)
	}
	if d.HeadRefName == "" || d.BaseRefName == "" {
		return rebasePlan{}, fmt.Errorf("%s: gh returned no head/base branch name", ref)
	}
	if err := r.checkRepo(ctx, ref, d.HeadRepository.NameWithOwner); err != nil {
		return rebasePlan{}, err
	}
	return rebasePlan{base: d.BaseRefName, branch: d.HeadRefName}, nil
}

func (r *Rebaser) prDetail(ctx context.Context, ref Ref) (prDetail, error) {
	raw, err := r.GH.Out(ctx, "pr", "view", fmt.Sprint(ref.Number), "--repo", ref.Slug(),
		"--json", "number,title,state,author,baseRefName,headRefName,headRepositoryOwner,headRepository")
	if err != nil {
		return prDetail{}, fmt.Errorf("gh pr view %s: %w", ref, err)
	}
	var d prDetail
	if err := json.Unmarshal(raw, &d); err != nil {
		return prDetail{}, fmt.Errorf("decode gh pr view %s: %w", ref, err)
	}
	return d, nil
}

// checkRepo enforces: real worktree, not detached, clean, right remote.
// The origin may be the PR's repository or the PR head's repository (a fork),
// which is what a fork clone looks like.
func (r *Rebaser) checkRepo(ctx context.Context, ref Ref, headSlug string) error {
	top, err := r.probe(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("%s is not a git worktree: %w", r.RepoPath, err)
	}
	if _, err := r.probe(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); err != nil {
		return fmt.Errorf("detached HEAD in %s: check out a branch first (refusing to rebase)", top)
	}
	status, err := r.probe(ctx, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("git status in %s: %w", top, err)
	}
	if status != "" {
		return fmt.Errorf("working tree in %s is dirty (%d changed path(s)); commit or stash first",
			top, len(strings.Split(status, "\n")))
	}
	// Read the raw config value: `git remote get-url` would apply url.*.insteadOf
	// rewrites, and the configured URL is what identifies the repository.
	origin, err := r.probe(ctx, "config", "--get", "remote.origin.url")
	if err != nil {
		return fmt.Errorf("no origin remote in %s: %w", top, err)
	}
	slug, ok := ParseRemoteSlug(origin)
	if !ok {
		return fmt.Errorf("origin remote %q does not look like a GitHub URL", origin)
	}
	if !strings.EqualFold(slug, ref.Slug()) && !strings.EqualFold(slug, headSlug) {
		return fmt.Errorf("origin of %s is %s, which is neither %s nor its head repository %q (wrong repository?)",
			top, slug, ref.Slug(), headSlug)
	}
	r.printf("repo: %s (%s)\n", top, slug)
	return nil
}
