package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ForkSyncer performs `pr-sync sync-fork`.
type ForkSyncer struct {
	Git      Runner
	GH       Runner
	Out      io.Writer
	RepoPath string
	Branch   string
	DryRun   bool
	Confirm  ConfirmFunc
}

type repoInfo struct {
	Name          string `json:"name"`
	DefaultBranch string `json:"default_branch"`
	Fork          bool   `json:"fork"`
	Owner         struct {
		Login string `json:"login"`
	} `json:"owner"`
	Parent *struct {
		FullName      string `json:"full_name"`
		Name          string `json:"name"`
		DefaultBranch string `json:"default_branch"`
		Owner         struct {
			Login string `json:"login"`
		} `json:"owner"`
	} `json:"parent"`
}

func (f *ForkSyncer) printf(format string, args ...any) { fmt.Fprintf(f.Out, format, args...) }

func (f *ForkSyncer) cmd(ctx context.Context, args ...string) ([]byte, error) {
	f.printf("$ git %s\n", strings.Join(args, " "))
	if f.DryRun {
		return nil, nil
	}
	return f.Git.Out(ctx, args...)
}

func (f *ForkSyncer) probe(ctx context.Context, args ...string) (string, error) {
	out, err := f.Git.Out(ctx, args...)
	return strings.TrimSpace(string(out)), err
}

// Run fast-forwards a local branch from upstream and publishes it to origin.
func (f *ForkSyncer) Run(ctx context.Context) error {
	top, err := f.probe(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("%s is not a git worktree: %w", f.RepoPath, err)
	}
	origin, err := f.probe(ctx, "config", "--get", "remote.origin.url")
	if err != nil {
		return fmt.Errorf("no origin remote in %s: %w", top, err)
	}
	slug, ok := ParseRemoteSlug(origin)
	if !ok {
		return fmt.Errorf("origin remote %q does not look like a GitHub URL", origin)
	}

	info, err := f.repoInfo(ctx, slug)
	if err != nil {
		return err
	}
	if info.Parent == nil {
		return fmt.Errorf("%s is not a fork (gh reports no parent); nothing to sync", slug)
	}
	if info.Parent.Owner.Login == "" || info.Parent.Name == "" {
		return fmt.Errorf("%s: gh returned an incomplete parent", slug)
	}
	parentSlug := info.Parent.Owner.Login + "/" + info.Parent.Name
	branch := f.Branch
	if branch == "" {
		branch = info.DefaultBranch
	}
	if branch == "" {
		branch = info.Parent.DefaultBranch
	}
	if branch == "" {
		return errors.New("cannot determine a branch to sync; pass --branch")
	}
	f.printf("repo: %s\nfork: %s\nupstream: %s\nbranch: %s\n", top, slug, parentSlug, branch)

	if err := f.ensureUpstream(ctx, parentSlug); err != nil {
		return err
	}

	if _, err := f.cmd(ctx, "fetch", "--no-tags", "upstream"); err != nil {
		return fmt.Errorf("fetch upstream: %w", err)
	}

	local, err := f.probe(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	switch {
	case err != nil:
		// No local branch yet: create it from upstream.
		if _, cerr := f.cmd(ctx, "checkout", "-b", branch, "--track", "upstream/"+branch); cerr != nil {
			return fmt.Errorf("create local branch %s from upstream/%s: %w", branch, branch, cerr)
		}
	default:
		if cur, cerr := f.probe(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); cerr != nil || cur != branch {
			if _, cerr := f.cmd(ctx, "checkout", branch); cerr != nil {
				return fmt.Errorf("checkout %s: %w", branch, cerr)
			}
		}
		if _, cerr := f.cmd(ctx, "merge", "--ff-only", "upstream/"+branch); cerr != nil {
			return fmt.Errorf("local %s has diverged from upstream/%s; resolve by hand (refusing to force local history)", branch, branch)
		}
		_ = local
	}

	if !f.DryRun {
		if f.Confirm == nil {
			return errors.New("refusing to push without --yes in a non-interactive environment")
		}
		ok, cerr := f.Confirm(fmt.Sprintf("force-with-lease push %s to origin?", branch))
		if cerr != nil {
			return cerr
		}
		if !ok {
			return errors.New("aborted: push declined")
		}
	}
	if _, err := f.cmd(ctx, "push", "--force-with-lease", "origin", branch); err != nil {
		return fmt.Errorf("push --force-with-lease origin %s: %w", branch, err)
	}
	if f.DryRun {
		f.printf("dry run: nothing above was executed\n")
		return nil
	}
	f.printf("done: %s synced from upstream/%s\n", branch, branch)
	return nil
}

func (f *ForkSyncer) repoInfo(ctx context.Context, slug string) (repoInfo, error) {
	raw, err := f.GH.Out(ctx, "api", "repos/"+slug)
	if err != nil {
		return repoInfo{}, fmt.Errorf("gh api repos/%s: %w", slug, err)
	}
	var info repoInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return repoInfo{}, fmt.Errorf("decode repos/%s: %w", slug, err)
	}
	return info, nil
}

// ensureUpstream points the upstream remote at the fork's parent.
func (f *ForkSyncer) ensureUpstream(ctx context.Context, parentSlug string) error {
	want := "https://github.com/" + parentSlug + ".git"
	existing, err := f.probe(ctx, "config", "--get", "remote.upstream.url")
	if err != nil {
		// Missing remote: add it. In a dry run this is printed, not executed.
		f.printf("remote upstream is missing; it would be added as %s\n", want)
		if _, cerr := f.cmd(ctx, "remote", "add", "upstream", want); cerr != nil {
			return fmt.Errorf("add upstream remote: %w", cerr)
		}
		return nil
	}
	if got, ok := ParseRemoteSlug(existing); ok && !strings.EqualFold(got, parentSlug) {
		return fmt.Errorf("remote upstream already points at %s, expected %s (fix it by hand)", got, parentSlug)
	}
	return nil
}
