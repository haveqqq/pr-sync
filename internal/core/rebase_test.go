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

// newRebaser wires a Rebaser against a temp repo plus a fake gh.
func newRebaser(t *testing.T, repo *testsupport.Repo, gh *fakeGH, dryRun bool, out *bytes.Buffer) *core.Rebaser {
	t.Helper()
	return &core.Rebaser{
		Git:      core.ExecRunner{Name: "git", Dir: repo.Work},
		GH:       gh,
		Out:      out,
		Me:       "tester",
		RepoPath: repo.Work,
		DryRun:   dryRun,
		Confirm:  func(string) (bool, error) { return true, nil },
	}
}

func fixtureRef() core.Ref {
	return core.Ref{Owner: testsupport.GitHubOwner, Repo: testsupport.GitHubRepo, Number: 7}
}

func fixtureGH(detail string) *fakeGH {
	gh := newFakeGH()
	gh.json["pr view"] = detail
	return gh
}

// TestRebaseClean is integration case 1: no conflicts, the rebased branch is
// pushed to the bare remote with --force-with-lease.
func TestRebaseClean(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	gh := fixtureGH(prViewJSON("tester", "OPEN", "main", "feature", "tester"))
	var out bytes.Buffer

	r := newRebaser(t, repo, gh, false, &out)
	if err := r.Run(context.Background(), fixtureRef()); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}

	// Local branch now contains the base commit that it was missing.
	if !isAncestor(t, repo, repo.CommitB, "feature") {
		t.Fatalf("feature does not contain the new base commit\n%s", out.String())
	}
	local := repo.Commit(t, "feature")
	remote := repo.RemoteFeature(t)
	if local != remote {
		t.Fatalf("remote feature = %s, want local %s", remote, local)
	}

	cmds := out.String()
	if !strings.Contains(cmds, "git push --force-with-lease origin feature") {
		t.Fatalf("push was not --force-with-lease:\n%s", cmds)
	}
	if strings.Contains(cmds, "push --force ") || strings.Contains(cmds, "push -f ") {
		t.Fatalf("bare force push found:\n%s", cmds)
	}
	if !strings.Contains(cmds, "git rebase origin/main") {
		t.Fatalf("expected an explicit rebase onto origin/main:\n%s", cmds)
	}
}

// TestRebaseDryRun shows the plan and changes nothing.
func TestRebaseDryRun(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	beforeRemote := repo.RemoteFeature(t)
	beforeLocal := repo.Commit(t, "feature")
	gh := fixtureGH(prViewJSON("tester", "OPEN", "main", "feature", "tester"))
	var out bytes.Buffer

	r := newRebaser(t, repo, gh, true, &out)
	if err := r.Run(context.Background(), fixtureRef()); err != nil {
		t.Fatalf("dry run: %v\n%s", err, out.String())
	}
	if got := repo.RemoteFeature(t); got != beforeRemote {
		t.Fatalf("dry run moved the remote: %s -> %s", beforeRemote, got)
	}
	if got := repo.Commit(t, "feature"); got != beforeLocal {
		t.Fatalf("dry run moved the local branch: %s -> %s", beforeLocal, got)
	}
	cmds := out.String()
	for _, want := range []string{
		"git fetch --no-tags origin main",
		"git rebase origin/main",
		"git push --force-with-lease origin feature",
	} {
		if !strings.Contains(cmds, want) {
			t.Fatalf("dry run output missing %q:\n%s", want, cmds)
		}
	}
}

// TestRebaseConflict is integration case 2: conflict -> abort, worktree
// restored, nothing pushed, ConflictError (exit code 3 in the CLI).
func TestRebaseConflict(t *testing.T) {
	repo := testsupport.NewRepo(t, true)
	beforeRemote := repo.RemoteFeature(t)
	gh := fixtureGH(prViewJSON("tester", "OPEN", "main", "feature", "tester"))
	var out bytes.Buffer

	r := newRebaser(t, repo, gh, false, &out)
	err := r.Run(context.Background(), fixtureRef())
	if err == nil {
		t.Fatalf("expected a conflict error\n%s", out.String())
	}
	var ce *core.ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("error is %T (%v), want *core.ConflictError", err, err)
	}
	if !errors.Is(err, core.ErrConflict) {
		t.Fatalf("errors.Is(err, ErrConflict) = false")
	}
	if len(ce.Files) != 1 || ce.Files[0] != "conflict.txt" {
		t.Fatalf("conflict files = %v, want [conflict.txt]", ce.Files)
	}

	// The worktree is back to the PR commit and has no rebase state left.
	if got := repo.FileContent(t, "conflict.txt"); got != "feature version\n" {
		t.Fatalf("conflict.txt = %q, want the PR's version", got)
	}
	if status := strings.TrimSpace(repo.Git(t, "status", "--porcelain")); status != "" {
		t.Fatalf("worktree is not clean after abort: %q", status)
	}
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if _, statErr := os.Stat(filepath.Join(repo.Work, ".git", dir)); statErr == nil {
			t.Fatalf("%s still exists: abort did not finish", dir)
		}
	}
	if got := repo.RemoteFeature(t); got != beforeRemote {
		t.Fatalf("remote changed after a conflicted rebase: %s -> %s", beforeRemote, got)
	}
	if strings.Contains(out.String(), "git push") {
		t.Fatalf("pushed despite conflict:\n%s", out.String())
	}
}

// TestRebaseDirtyWorktree is integration case 3: a dirty tree is refused
// before anything is fetched, rebased or pushed.
func TestRebaseDirtyWorktree(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	beforeRemote := repo.RemoteFeature(t)
	repo.WriteFile(t, "base.txt", "uncommitted change\n")
	gh := fixtureGH(prViewJSON("tester", "OPEN", "main", "feature", "tester"))
	var out bytes.Buffer

	r := newRebaser(t, repo, gh, false, &out)
	err := r.Run(context.Background(), fixtureRef())
	if err == nil {
		t.Fatalf("expected a dirty-worktree refusal\n%s", out.String())
	}
	if !strings.Contains(err.Error(), "dirty") {
		t.Fatalf("error = %v, want it to mention a dirty worktree", err)
	}
	if strings.Contains(out.String(), "git rebase") || strings.Contains(out.String(), "git push") {
		t.Fatalf("ran git commands despite a dirty tree:\n%s", out.String())
	}
	if got := repo.RemoteFeature(t); got != beforeRemote {
		t.Fatalf("remote changed: %s -> %s", beforeRemote, got)
	}
}

func TestRebaseRefusesDetachedHEAD(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	repo.Git(t, "checkout", "-q", "--detach", "HEAD")
	gh := fixtureGH(prViewJSON("tester", "OPEN", "main", "feature", "tester"))
	var out bytes.Buffer

	err := newRebaser(t, repo, gh, false, &out).Run(context.Background(), fixtureRef())
	if err == nil || !strings.Contains(err.Error(), "detached HEAD") {
		t.Fatalf("error = %v, want a detached HEAD refusal", err)
	}
}

func TestRebaseRefusesForeignPR(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	gh := fixtureGH(prViewJSON("someone-else", "OPEN", "main", "feature", "someone-else"))
	var out bytes.Buffer

	err := newRebaser(t, repo, gh, false, &out).Run(context.Background(), fixtureRef())
	if err == nil || !strings.Contains(err.Error(), "authored by") {
		t.Fatalf("error = %v, want an ownership refusal", err)
	}
	if strings.Contains(out.String(), "git fetch") {
		t.Fatalf("fetched before the ownership check:\n%s", out.String())
	}
}

func TestRebaseRefusesWrongRepository(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	gh := fixtureGH(prViewJSON("tester", "OPEN", "main", "feature", "tester"))
	var out bytes.Buffer

	other := core.Ref{Owner: "other-org", Repo: "other-repo", Number: 7}
	err := newRebaser(t, repo, gh, false, &out).Run(context.Background(), other)
	if err == nil || !strings.Contains(err.Error(), "wrong repository") {
		t.Fatalf("error = %v, want an origin mismatch refusal", err)
	}
}

func TestRebaseRefusesNonInteractiveWithoutYes(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	beforeLocal := repo.Commit(t, "feature")
	gh := fixtureGH(prViewJSON("tester", "OPEN", "main", "feature", "tester"))
	var out bytes.Buffer

	r := newRebaser(t, repo, gh, false, &out)
	r.Confirm = nil // non-interactive, no --yes
	err := r.Run(context.Background(), fixtureRef())
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("error = %v, want a --yes refusal", err)
	}
	if got := repo.Commit(t, "feature"); got != beforeLocal {
		t.Fatalf("rebased without consent: %s -> %s", beforeLocal, got)
	}
}

// TestRebaseAcceptsForkCloneOrigin allows the common setup where the local
// clone's origin is the PR's head fork rather than the base repository.
func TestRebaseAcceptsForkCloneOrigin(t *testing.T) {
	repo := testsupport.NewRepo(t, false)
	gh := fixtureGH(prViewJSONFor("tester", "OPEN", "main", "feature", "tester", testsupport.Slug()))
	var out bytes.Buffer

	ref := core.Ref{Owner: "upstreamowner", Repo: "upstreamrepo", Number: 7}
	if err := newRebaser(t, repo, gh, true, &out).Run(context.Background(), ref); err != nil {
		t.Fatalf("fork origin rejected: %v\n%s", err, out.String())
	}
}

func isAncestor(t *testing.T, repo *testsupport.Repo, ancestor, ref string) bool {
	t.Helper()
	out := repo.Git(t, "rev-list", ref)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) == ancestor {
			return true
		}
	}
	return false
}
