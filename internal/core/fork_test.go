package core_test

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haveqqq/pr-sync/internal/core"
	"github.com/haveqqq/pr-sync/internal/testsupport"
)

const upstreamSlug = "upstreamowner/upstreamrepo"

// forkFixture builds a clone of a "fork" whose upstream has one commit the fork
// does not have, plus a fake gh that reports the fork's parent.
func forkFixture(t *testing.T) (*testsupport.Repo, *fakeGH, string) {
	t.Helper()
	repo := testsupport.NewRepo(t, false)

	up := filepath.Join(repo.Root, "upstream.git")
	repo.GitIn(t, repo.Root, "init", "-q", "--bare", up)

	// One commit on upstream/main that the fork's main does not have.
	repo.Git(t, "checkout", "-q", "-b", "upstream-ahead", "origin/main")
	repo.WriteFile(t, "upstream.txt", "upstream work\n")
	repo.Git(t, "add", "-A")
	repo.Git(t, "commit", "-q", "-m", "upstream moved on")
	ahead := repo.Commit(t, "HEAD")
	repo.Git(t, "push", "-q", testsupport.FileURL(up), "upstream-ahead:refs/heads/main")
	repo.Git(t, "checkout", "-q", "feature")
	repo.Git(t, "branch", "-q", "-D", "upstream-ahead")

	// Upstream is reachable only through the local bare repo.
	upURL := "https://github.com/" + upstreamSlug + ".git"
	repo.Git(t, "config", "url."+testsupport.FileURL(up)+".insteadOf", upURL)

	gh := newFakeGH()
	gh.json["repos/"+testsupport.Slug()] = `{"name":"testrepo","default_branch":"main","fork":true,
		"owner":{"login":"testowner"},
		"parent":{"full_name":"` + upstreamSlug + `","name":"upstreamrepo","default_branch":"main",
		"owner":{"login":"upstreamowner"}}}`
	return repo, gh, ahead
}

func newForkSyncer(repo *testsupport.Repo, gh *fakeGH, out *bytes.Buffer, dryRun bool) *core.ForkSyncer {
	return &core.ForkSyncer{
		Git:      core.ExecRunner{Name: "git", Dir: repo.Work},
		GH:       gh,
		Out:      out,
		RepoPath: repo.Work,
		Branch:   "main",
		DryRun:   dryRun,
		Confirm:  func(string) (bool, error) { return true, nil },
	}
}

func TestSyncForkDryRunChangesNothing(t *testing.T) {
	repo, gh, ahead := forkFixture(t)
	beforeOrigin := repo.BareGit(t, "rev-parse", "refs/heads/main")
	beforeUpstream := repo.Commit(t, "origin/main")
	var out bytes.Buffer

	if err := newForkSyncer(repo, gh, &out, true).Run(context.Background()); err != nil {
		t.Fatalf("dry run: %v\n%s", err, out.String())
	}
	if got := quietGit(repo, t, "rev-parse", "--verify", "--quiet", "refs/heads/main"); got != "" {
		t.Fatalf("dry run created local main at %s", got)
	}
	if got := repo.Commit(t, "origin/main"); got != beforeUpstream {
		t.Fatalf("dry run moved origin/main: %s -> %s", beforeUpstream, got)
	}
	if got := repo.BareGit(t, "rev-parse", "refs/heads/main"); got != beforeOrigin {
		t.Fatalf("dry run pushed to origin: %s -> %s", beforeOrigin, got)
	}
	if url := quietGit(repo, t, "config", "--get", "remote.upstream.url"); url != "" {
		t.Fatalf("dry run added the upstream remote: %s", url)
	}
	cmds := out.String()
	for _, want := range []string{
		"git remote add upstream https://github.com/" + upstreamSlug + ".git",
		"git fetch --no-tags upstream",
		"git checkout -b main --track upstream/main",
		"git push --force-with-lease origin main",
	} {
		if !strings.Contains(cmds, want) {
			t.Fatalf("dry run output missing %q:\n%s", want, cmds)
		}
	}
	_ = ahead
}

func TestSyncForkAppliesAndPushes(t *testing.T) {
	repo, gh, ahead := forkFixture(t)
	var out bytes.Buffer

	if err := newForkSyncer(repo, gh, &out, false).Run(context.Background()); err != nil {
		t.Fatalf("apply: %v\n%s", err, out.String())
	}
	if got := repo.Commit(t, "main"); got != ahead {
		t.Fatalf("local main = %s, want %s\n%s", got, ahead, out.String())
	}
	if got := repo.BareGit(t, "rev-parse", "refs/heads/main"); got != ahead {
		t.Fatalf("origin main = %s, want %s", got, ahead)
	}
	if !strings.Contains(out.String(), "push --force-with-lease origin main") {
		t.Fatalf("missing leased push:\n%s", out.String())
	}
}

func TestSyncForkRefusesNonFork(t *testing.T) {
	repo, gh, _ := forkFixture(t)
	gh.json["repos/"+testsupport.Slug()] = `{"name":"testrepo","default_branch":"main","fork":false,"owner":{"login":"testowner"}}`
	var out bytes.Buffer

	err := newForkSyncer(repo, gh, &out, true).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not a fork") {
		t.Fatalf("error = %v, want a not-a-fork refusal", err)
	}
}

func TestSyncForkRefusesDivergedLocalBranch(t *testing.T) {
	repo, gh, _ := forkFixture(t)
	// Extra local commit on main that upstream does not have.
	repo.Git(t, "checkout", "-q", "-b", "main", "--track", "origin/main")
	repo.WriteFile(t, "local-only.txt", "local\n")
	repo.Git(t, "add", "-A")
	repo.Git(t, "commit", "-q", "-m", "local only")
	repo.Git(t, "checkout", "-q", "feature")
	var out bytes.Buffer

	err := newForkSyncer(repo, gh, &out, false).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "diverged") {
		t.Fatalf("error = %v, want a diverged refusal\n%s", err, out.String())
	}
}

// quietGit runs git in the work clone and returns "" when the command fails.
func quietGit(repo *testsupport.Repo, t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo.Work
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
