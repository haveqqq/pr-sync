# pr-sync

Keep many open pull requests healthy from one terminal.

Eight PRs in flight means eight `gh pr view` calls to answer the same four
questions: does it conflict, is CI red, has anyone asked for changes, how far
behind is the base? `pr-sync status` answers all of them in one sorted table,
and `pr-sync rebase` brings one PR up to date without ever issuing a bare
`git push --force`.

- Go 1.22+, single static binary, no runtime dependencies.
- GitHub access goes through your local, already-logged-in `gh` — no token
  handling of its own.
- Only dependency on disk is `git` and `gh`.

## Install

```sh
GOPROXY=https://goproxy.cn,direct GOSUMDB=sum.golang.google.cn \
  go build -o dist/pr-sync.exe ./cmd/pr-sync
# or
go install github.com/haveqqq/pr-sync/cmd/pr-sync@latest
```

Requires `gh auth login` to have been run. `pr-sync status` is read-only.

## status

```
pr-sync status [--json] [--limit 50] [--no-color]
```

One table row per open PR authored by the current gh account
(`gh search prs --author @me --state open`), sorted by risk:

| rank | risk | meaning |
|------|------|---------|
| 1 | `CONFLICT` | the branch conflicts with its base |
| 2 | `fail` (CI) | at least one check failed |
| 3 | `changes` | changes requested |
| 4 | behind > 0 | the base has commits this PR does not have |
| 5 | waiting | everything else, including "review required" |
| last | unverified | the PR lookup itself failed |

Ties inside a bucket break on more commits behind, then most recent update,
then ref name, so the output is stable between runs.

Columns: `REF` (`repo#number`) · `TITLE` (clipped, CJK-width aware) ·
`CONFLICT` · `CI` (`pass` / `fail` / `run` / `none` / `?`) ·
`REVIEW` (`approved` / `changes` / `required` / `none` / `?`) ·
`BEHIND` (commits) · `UPDATED`. ANSI color is on only when stdout is a
terminal; `--no-color` and `NO_COLOR` turn it off.

One failing PR never hides the others: the row stays with `?` in the unknown
columns, and every failure is listed again at the bottom.

Real run (2026-12-12, titles clipped by the table itself):

```
$ pr-sync status
REF                  TITLE                                     CONFLICT  CI     REVIEW    BEHIND  UPDATED
desktop-cc-gui#1620  fix(pi): 压缩记录重载后折成灰色幕布行（…  CONFLICT  pass   none      8       54m
desktop-cc-gui#1624  fix(history): 工作区历史收录压缩的 Code…  CONFLICT  pass   none      8       55m
openui#1912          test(cli): cover package-manager detect…  ok        fail   required  12      1d
desktop-cc-gui#1612  fix(markdown): 文件预览把本地图片解析成…  ok        pass   none      43      54m
desktop-cc-gui#1627  fix(terminal): REG_MULTI_SZ 环境变量里…   ok        pass   none      18      55m
desktop-cc-gui#1628  fix(codex): /compact 走 App Server 原生…  ok        pass   none      8       55m

6 open PRs: 2 conflict · 1 CI failing · 0 changes requested · 3 behind · 0 waiting
```

`--json` gives the same data with no formatting:

```json
{
  "prs": [
    {
      "ref": "zhukunpenglinyutong/desktop-cc-gui#1620",
      "repo": "zhukunpenglinyutong/desktop-cc-gui",
      "number": 1620,
      "title": "fix(pi): 压缩记录重载后折成灰色幕布行（#1618）",
      "url": "https://github.com/zhukunpenglinyutong/desktop-cc-gui/pull/1620",
      "conflict": "conflict",
      "ci": "green",
      "review": "none",
      "behind": 8,
      "updated_at": "2026-12-12T15:14:08Z"
    }
  ],
  "errors": []
}
```

`behind` is `-1` when it could not be computed (`?` in the table).

## rebase

```
pr-sync rebase <owner/repo#n> [--repo PATH] [--dry-run] [--yes]
```

Plan, in order, with every precondition checked before anything is written:

1. `gh pr view` — the PR must be open and authored by the current `gh` user.
2. The local repo must be a real worktree, on a branch (not detached), with a
   clean index/worktree, and its `origin` must be either the PR's repository or
   the PR's head repository (a fork clone).
3. `git fetch --no-tags origin <base>` then `git fetch --no-tags origin <head>`
   — the second fetch is what gives `--force-with-lease` its expected value.
4. Check out the PR branch (creating it from `origin/<head>` with `--track` if
   it is not local yet).
5. `git rebase origin/<base>`.
6. On conflict: `git rebase --abort`, list the conflicted paths, exit **3**,
   push nothing.
7. On success: `git push --force-with-lease origin <head>`. A bare
   `git push --force` is never constructed anywhere in the code.

`--dry-run` prints every command and runs none of them; the read-only checks
still run so the plan is real:

```
$ pr-sync rebase zhukunpenglinyutong/desktop-cc-gui#1628 \
    --repo C:/Users/Administrator/AppData/Local/Temp/dcg-demo --dry-run
repo: C:/Users/Administrator/AppData/Local/Temp/dcg-demo (haveqqq/desktop-cc-gui)
$ git fetch --no-tags origin v1.3.0
$ git fetch --no-tags origin fix/codex-native-compact-1623
$ git checkout -b fix/codex-native-compact-1623 --track origin/fix/codex-native-compact-1623
$ git rebase origin/v1.3.0
$ git push --force-with-lease origin fix/codex-native-compact-1623
dry run: nothing above was executed
```

Without `--dry-run`, consent is required: `--yes` skips the prompt; with no
`--yes` and no terminal to prompt on, pr-sync refuses before touching the
branch.

```
$ pr-sync rebase CornerstoneCode/heypocket-to-obsidian#19 --dry-run
error: CornerstoneCode/heypocket-to-obsidian#19 is authored by "CornerstoneCode", not the current user "haveqqq"
```

Exit codes: `0` ok · `1` refused or failed · `2` usage · `3` rebase conflict
(aborted, nothing pushed).

## sync-fork

```
pr-sync sync-fork [--repo PATH] [--branch BRANCH] [--dry-run] [--yes]
```

1. `gh api repos/{owner}/{repo}` — must be a fork with a parent.
2. Add the `upstream` remote from the parent if it is missing (and refuse if an
   existing `upstream` points somewhere else).
3. `git fetch --no-tags upstream`.
4. Fast-forward the local branch (`--branch`, default: the fork's default
   branch) to `upstream/<branch>`; a diverged local branch is refused rather
   than rewritten.
5. `git push --force-with-lease origin <branch>`.

Dry run is the default: without `--yes` nothing is changed, only printed.

## Safety

What pr-sync will refuse, loudly, instead of doing something clever:

- a PR you did not author, or one that is no longer open;
- a detached HEAD, a dirty worktree, or a clone whose `origin` is neither the
  PR's repository nor its head fork;
- any push without `--yes` in a non-interactive shell;
- resolving conflicts, merging, amending, or editing PR descriptions — it only
  reports them;
- `--force` without `--lease`, anywhere, ever.

The integration tests never touch a real PR: they build a temporary git repo
plus a local bare remote and rewrite the GitHub-shaped `origin` URL to that
local path with `url.*.insteadOf`, so a mistaken push cannot leave the machine.

## Limitations

- `rebase` fetches the base from `origin` only. If your clone's origin is your
  fork and the base branch lives upstream, either clone the base repository or
  add an `upstream` remote and fetch the base yourself first.
- `behind` needs the compare API (`repos/{repo}/compare/{base}...{head}`): two
  `gh` calls per PR, against your own rate limit. Fine for tens of PRs.
- GitHub computes `mergeable` lazily; a PR that was just updated can report
  `UNKNOWN` (shown as `?`). Re-run a few seconds later.
- Status is per-PR fan-out (4 at a time), not a single GraphQL query — that is
  what makes one bad row survive the rest.
- On legacy Windows consoles that do not enable VT processing, use
  `--no-color`. Windows Terminal, git-bash and mintty are fine.
- No caching: every run costs `1 + 2N` gh calls.

## Tests

```sh
go test ./...
gofmt -l . && go vet ./...
```

Pure logic: PR reference parsing, remote URL parsing, CI/review/conflict
classification, risk ordering and tie-breaking, compare decoding, relative
timestamps, table width and truncation.

Integration (temporary repos and bare remotes only):

| test | asserts |
|------|---------|
| `TestRebaseClean` | clean rebase lands on the bare remote, push is `--force-with-lease` |
| `TestRebaseConflict` | conflict aborts, worktree restored, files listed, remote untouched |
| `TestRebaseDirtyWorktree` | dirty tree refused before any fetch/rebase/push |
| `TestRebaseDryRun` | commands printed, local and remote refs unchanged |
| `TestRebaseRefusesDetachedHEAD` / `RefusesForeignPR` / `RefusesWrongRepository` / `RefusesNonInteractiveWithoutYes` / `AcceptsForkCloneOrigin` | every guard |
| `TestSyncFork*` | dry run is a no-op, apply fast-forwards and pushes, non-fork and diverged branch refused |
| `TestCollect*` | risk order, per-PR failure isolation, `--json` shape, `--limit` pass-through |
| `TestRunRebaseExitsThreeOnConflict` / `ExitsZeroOnSuccess` | real CLI exit codes |
