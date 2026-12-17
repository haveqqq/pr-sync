# pr-sync

English | [简体中文](README.zh-CN.md)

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

Requires `gh auth login` to have been run. `pr-sync status`, `pr-sync discover` and `pr-sync ui` are read-only.

## status

```
pr-sync status [--json] [--limit 50] [--no-color] [--filter BUCKET] [--sort COLUMN] [--desc]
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

### CI verdicts

`statusCheckRollup` is not a flat "any red fails the PR" list; it is judged the
way GitHub does:

| `CI` | meaning |
|------|---------|
| `pass` | every judged check is green |
| `fail` | a check failed, timed out, or could not start |
| `blocked` (`blocked_by_owner`) | the only red is somebody else's action: `ACTION_REQUIRED` (a maintainer must approve a first-time contributor's CI), or a third-party authorization gate |
| `run` | a check is queued, running, or has no conclusion yet |
| `none` | the PR has no checks at all |
| `?` | the rollup could not be decoded |

- Checks are grouped by name (`context` for StatusContexts; an entry with
  neither stays on its own). Only the newest run of each name counts, so a
  re-run replaces the run it superseded; timestamps (`completedAt` /
  `startedAt`) decide "newest", and without them the later entry in the rollup
  wins.
- `CANCELLED` and `STALE` runs never make a PR red.
- An empty or null `conclusion`, or a `status` other than `COMPLETED`, is
  `run`, not `fail`.
- Precedence is `fail` → `blocked` → `run` → `pass`: a red check outranks
  everything, and an owner gate outranks "still running" because waiting will
  not clear it.
- A failing Vercel check whose link is `vercel.com/git/authorize?team=…` is a
  team invite, not a verdict on the build: `blocked`, not `fail`.
- Entries with no `name`, no `conclusion` or no link are tolerated. They never
  panic, never fabricate a verdict, and a nameless red still makes the PR red.

### Who is it waiting on

`WAITING` and `LAST` sit between `BEHIND` and `UPDATED`:

- `WAITING` — who has to move next: `you` (a conflict, red CI, or review
  changes on our own PR) · `maintainer` (a review, or an owner/third-party
  gate) · `ci` (checks still running) · `nobody` (nothing pending) · `?` (the
  lookup failed).
- `LAST` — the newest comment or review on the PR (author and age), or `-`.

`--filter` keeps one bucket (`all`, `conflict`, `ci-failing`,
`changes-requested`, `behind`, `waiting`, `unverified`); `--sort
repo|number|updated|behind [--desc]` orders the table by a column instead of
the risk order. Unknown values (`behind ?`, no update time) always sink to the
bottom and ties break on the ref, so both directions are deterministic. The
summary line describes the rows that are left. `--filter` applies to `--json`
too; `--sort` only affects the table.

Columns: `REF` (`repo#number`) · `TITLE` (clipped, CJK-width aware) ·
`CONFLICT` · `CI` (`pass` / `fail` / `run` / `none` / `?`) ·
`REVIEW` (`approved` / `changes` / `required` / `none` / `?`) ·
`BEHIND` (commits) · `WAITING` (`you` / `maintainer` / `ci` / `nobody` / `?`) ·
`LAST` (newest comment/review: author and age) · `UPDATED`. ANSI color is on
only when stdout is a terminal; `--no-color` and `NO_COLOR` turn it off.

One failing PR never hides the others: the row stays with `?` in the unknown
columns, and every failure is listed again at the bottom.

Real run (2026-12-17, titles clipped by the table itself):

```
$ pr-sync status
REF                  TITLE                                     CONFLICT  CI       REVIEW    BEHIND  WAITING     LAST              UPDATED
cc-switch#10565      fix(windows): update globally installed…  ok        pass     required  98      maintainer  haveqqq 1d        1d
desktop-cc-gui#1651  fix(commands): / 面板补上 CLI 内置与插…   ok        pass     none      23      nobody      -                 1h
cc-switch#10628      fix(usage): include hidden reasoning ti…  ok        pass     required  12      maintainer  haveqqq 21h       21h
openui#1912          test(cli): cover package-manager detect…  ok        blocked  required  0       maintainer  haveqqq 2h        2h
SQLiteAnything#2     feat(es): 补齐 fuzzy / match_bool_prefi…  ok        none     none      0       nobody      -                 1d

16 open PRs: 0 conflict · 1 CI failing · 0 changes requested · 4 behind · 11 waiting · 1 CI blocked on someone else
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
      "updated_at": "2026-12-12T15:14:08Z",
      "risk": "conflict",
      "waiting_on": "author",
      "last_actor": "zhukunpenglinyutong",
      "last_event": "review",
      "last_activity_at": "2026-12-12T15:02:00Z"
    }
  ],
  "errors": []
}
```

`behind` is `-1` when it could not be computed (`?` in the table).

Rows also carry `head_branch` and `checks` (the individual
`statusCheckRollup` entries: `name` for CheckRuns, `context` for
StatusContexts, plus their state and URL), which `pr-sync ui` uses for branch
names and expandable CI details, and:

| field | meaning |
|-------|---------|
| `risk` | the bucket the row sorts into (`conflict`, `ci-failing`, `changes-requested`, `behind`, `waiting`, `unverified`) |
| `waiting_on` | `author` / `maintainer` / `ci` / `nobody` / `unknown` |
| `last_actor`, `last_event`, `last_activity_at` | newest comment (`comment`) or review (`review`) on the PR, omitted when there is none |
| `failed_checks` | `[{"name": …, "url": …}]` — the red checks after the rules above, which the panel lists inline |

The activity fields come from one batched GraphQL request (`gh api graphql`)
per 20 PRs, not one request per PR; when that request fails the fields stay
empty and nothing else changes — it is enrichment, not part of the verdict.

## discover

```
pr-sync discover [--repos FILE] [--label L1,L2] [--limit N] [--json] [--no-color]
```

Finds issues worth claiming across a list of watched repositories. For every
repository in `--repos` (default `repos.txt`, one `owner/name` per line, `#`
starts a comment) it reads the newest open issues (`--limit`, default 30,
`sort:updated-desc`), counts the pull requests merged in the last 30 days
through the search API, and classifies each issue:

- **claimed** — it has an assignee, or one of its comments contains the
  `/claim` token (case-insensitive, not adjacent to letters, digits or `_`, so
  `/claimed`, `/claiming` and `example.com/claim` are not claims);
- **linked PR** — its timeline has a `cross-referenced` event pointing at a
  pull request (a cross-referenced plain issue does not count);
- **actionable** — neither of the above.

Actionable issues are ranked by merged PRs in the last 30 days (`MERGED30`,
capped at the search API's 1,000-result window), ties broken by the most recent
update, then repository and number. `--label` may be repeated and take
comma-separated lists; an issue matches when it carries ANY of the labels.

```
$ pr-sync discover --repos repos.txt
REPO#NUM          AGE   COMMENTS  MERGED30  LABELS             TITLE                     REASON
acme/widgets#12   3h    4         12        good-first-issue   panel: sort chips         unclaimed; no linked PR; 12 merged PRs in 30d; updated 3h ago
acme/widgets#11   2d    4         5         help-wanted        docs: retry policy        unclaimed; no linked PR; 5 merged PRs in 30d; updated 2d ago
```

Columns are `REPO#NUM / AGE / COMMENTS / MERGED30 / LABELS / TITLE / REASON`;
the summary line below the table counts actionable, skipped, unverified issues
and unverified repositories.

`--json` prints the structured report instead of the table. The field names are
issue-radar's, so an existing consumer keeps working:

| field | meaning |
|-------|---------|
| `generated_at`, `options` | scan time and the echoed `labels` / `limit` / `window_days` |
| `repos[]` | per repository: `status` (`ok` / `unverified`), `merged30`, `merged30_capped`, `issues_scanned`, `actionable`, `skipped`, `unverified_issues`, `error` |
| `issues[]` | actionable findings, ranked: `rank`, `repo`, `number`, `title`, `url`, `comments`, `comments_truncated`, `labels`, `assignees`, `merged30`, `score`, `reason`, `reasons`, `updated_at` |
| `skipped[]` | filtered findings, with `claimed`, `claim_source` (`assignee` / `/claim`), `claimed_by`, `has_linked_pr`, `linked_prs[]` (`repo`, `number`, `title`, `url`, `state`, `merged`) |
| `errors[]` | repository-level failures as `{repo, error}` |

A failing repository (404, rate limit, broken timeline) is isolated: it becomes
`unverified` in `repos` and `errors`, the rest of the scan finishes, and the
exit code stays 0, so one bad entry never hides the others. A single issue
whose timeline cannot be read is listed as `unverified` in `skipped`.

Cost: one `search/issues` call and one `issue list` call per repository (one
more issue list per extra label), plus one timeline request per issue
inspected. Everything is read-only and goes through your local `gh`.

### Migrating from issue-radar

`issue-radar`'s scan now lives here; that repository keeps its tags and
releases and no longer gets new features.

| issue-radar | pr-sync |
|-------------|---------|
| `issue-radar scan --repos FILE ...` | `pr-sync discover --repos FILE ...` |
| `issue-radar scan --json` | `pr-sync discover --json` |
| `issue-radar ui --repos FILE` | `pr-sync ui --repos FILE` |
| `GET /api/report` | `GET /api/discover` |
| `POST /api/refresh` | `GET /api/discover?refresh=1` |

Flag names, the `repos.txt` format and the JSON keys are unchanged; `--repos`
keeps its `repos.txt` default and `--label` / `--limit` mean the same. The only
differences are the command name and the panel: discover is a tab in the
pr-sync panel next to the pull-request list instead of a separate page.

## ui

```
pr-sync ui [--port 8787] [--host 127.0.0.1] [--limit 50] [--interval 30s]
            [--repos FILE] [--label L1,L2] [--discover-limit 30]
```

A local, read-only web panel over the same collection as `status`. It binds
loopback by default and prints a clickable URL on startup:

```
$ pr-sync ui
pr-sync ui: http://127.0.0.1:8787 (limit 50, interval 30s) - Ctrl+C to stop
```

- `GET /` — an embedded single page (no CDN, no framework, works offline):
  summary chips for open / conflict / CI failing / changes requested / behind
  / waiting (plus unverified when a lookup failed), then one card per PR in
  the same risk order as `status` (conflict → CI failing → changes requested →
  behind → waiting → unverified). Each card links to the PR, shows the head
  branch, conflict/CI/review/behind/**waiting** badges, the last comment or
  review and the update time; CI checks expand to the per-check list, and the
  red ones are listed inline (up to three names plus "+N", each linking to its
  own `detailsUrl`). A PR whose lookup failed stays visible as `unverified`
  with its error text.
- The chips are filter buttons: click one to show only that bucket, click it
  again to clear (`Open` always shows everything). Above the list a sort bar
  (repo / PR / updated / behind) cycles ascending → descending → the default
  risk order, with the active column and direction marked (`aria-sort` +
  arrow). Both interactions act on the response already in the page, so a
  click costs no request and the poll interval is untouched.
- `GET /api/status` — JSON with the same `prs` / `errors` shape as
  `status --json`, plus `generated_at`, `summary` and `interval_seconds`. The
  server caches the latest collection, so repeated requests inside
  `--interval` do not call `gh` again. `GET /api/status?refresh=1` forces a
  fresh collection.
- `POST /api/refresh` — force a fresh collection now (the page's Refresh
  button).
- The page polls `/api/status` every `--interval`, shows the last update time,
  follows `prefers-color-scheme`, and stays usable on narrow screens.
- Bilingual panel: the 中文 / EN switch in the top-right corner re-renders every
  string in place (title, chips, badges, tooltips, empty state, error banner),
  without refetching, and remembers the choice in `localStorage`. A first visit
  follows the browser language (Chinese → Chinese, anything else → English) and
  `<html lang>` is kept in sync. The translations live in an embedded JSON
  table, so the page still ships with no extra requests or dependencies.
- When the PR list cannot be fetched (for example `gh` is not logged in),
  `/api/status` answers `502` with `{"error": "..."}` and the page shows the
  error; an empty result is `{"prs": []}` with an empty state. A failed
  attempt is cached for `--interval` too, so a broken `gh` is not hammered.
- A second tab, **Discover issues**, shows the `discover` scan: actionable
  issue cards (rank order, latest update, comment and merged-30 badges, labels
  and the reason line), the repositories that could not be scanned, and a
  per-repository table (`status`, `merged30`, scanned / actionable / skipped).
  `GET /api/discover` serves that report with the same JSON as
  `discover --json`; `GET /api/discover?refresh=1` forces a fresh scan. The
  scan is fetched the first time the tab is opened, never on page load, and its
  cache is separate from the PR collection (`DiscoverInterval`, 5 minutes by
  default), so leaving the tab open does not hammer the GitHub API.
  `--repos` picks the repository list (default `repos.txt`), `--label` and
  `--discover-limit` mirror `discover`. A missing `repos.txt` only disables
  this tab (the startup line says `discover off`); everything else keeps
  working.
- `--limit` has the same meaning as in `status`; `--host` / `--port` choose the
  listener (`--port 0` picks a free port). Collection is bounded by an internal
  timeout and every request has its own timeout.
- No authentication, single user, no PR actions: it is meant to run on
  loopback. Ctrl+C shuts the server down gracefully.

## checkout

```
pr-sync checkout <owner/repo#n | PR URL> [--repos-root DIR] [--path DIR] [--json]
```

One command from "where is that clone again" to "the PR code is on disk" — no
`cd`, no `gh pr checkout`.

1. Find the clone: `--path DIR` wins. Otherwise each `--repos-root` (default
   `D:/github`, or `repos_root` from the config file below) is read one level
   deep for a git worktree whose directory name matches the repository name,
   case-insensitively. Two matches are refused with both paths listed (pass
   `--path`); no match lists every root searched.
2. Refuse a dirty worktree before anything is fetched — untracked files
   included. pr-sync never stashes.
3. `git fetch --no-tags origin refs/pull/<n>/head`; when `origin` cannot serve
   the ref, the same fetch is retried on `upstream` (a fork clone keeps PR refs
   there). `gh` is not involved, so no extra login state is needed.
4. `git checkout -B pr-<n> FETCH_HEAD`: an existing local `pr-<n>` is moved to
   the fetched head instead of failing on a name clash.
5. Print the clone, the branch, the short HEAD sha and the next step.

```
$ pr-sync checkout cli/cli#9000 --repos-root D:/demo
repo:   D:/demo/cli
$ git fetch --no-tags origin refs/pull/9000/head
$ git checkout -B pr-9000 FETCH_HEAD
branch: pr-9000
head:   cc36d32a (origin)
next:   pr-sync rebase cli/cli#9000 --repo D:/demo/cli   # when it conflicts with its base
```

A pasted PR URL works too: `pr-sync checkout https://github.com/cli/cli/pull/9000`.

`--json` prints the four stable fields and nothing else, so stdout stays
parseable:

```json
{
  "repo_path": "D:/demo/cli",
  "branch": "pr-9000",
  "head_sha": "cc36d32a212a2b8b6611fb73549fe6d04fb6ec38",
  "remote": "origin"
}
```

`head_sha` is the full commit id; the text output abbreviates it.

The config file is optional and is read only when neither `--path` nor
`--repos-root` is given — `<user config dir>/pr-sync/config.json`
(`%AppData%\pr-sync\config.json` on Windows):

```json
{"repos_root": "D:/github"}
```

Failures say what to do next: a missing clone lists the roots searched, a
repository that has the PR ref on neither remote keeps the git stderr lines,
and a dirty tree names the clone and the changed-path count and asks you to
commit or stash them yourself. `checkout` never pushes, never stashes and
never merges — the same guardrail model as `rebase`. Exit codes: `0` ok · `1`
refused or failed · `2` usage.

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
    --repo D:/work/dcg-demo --dry-run
repo: D:/work/dcg-demo (haveqqq/desktop-cc-gui)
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
- switching branches over local changes (`checkout` refuses a dirty tree and
  never stashes it for you);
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
- No caching in `status`: every run costs `1 + 2N + ceil(N/20)` gh calls (the
  search, 2 per PR for the PR and its compare, and one batched GraphQL request
  per 20 PRs for the last comment/review). `ui` caches the last collection for
  `--interval`, so the page and repeated API calls stay free until then.
- `checkout` finds the clone by directory name: a clone renamed on disk needs
  `--path`. It does not verify that the PR is open, and it fetches the head
  only — no base branch, no push, no rebase.
- The `ui` API exposes the same per-PR data as `status` (plus `head_branch`
  and `checks`); CI details come from the same `statusCheckRollup`, so a PR
  whose lookup failed has no checks to expand.
- `discover` reads one timeline page (100 events) per issue and the first
  comment page (100) from `gh issue list`: a `/claim` or a linked PR beyond
  those pages is invisible, and the 30-day merged count stops being verifiable
  above the search API's 1,000-result window (`merged30_capped`, shown as
  `1000+`).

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
| `TestCollect*` | risk order, per-PR failure isolation, `--json` shape, `--limit` pass-through, `head_branch` / `checks`, one batched activity request, `waiting_on` / `failed_checks` |
| `TestCIFromChecksNewestRunPerNameWins` | a superseded `CANCELLED` run does not count, a re-run replaces its predecessor, `STALE` ignored |
| `TestCIFromChecksInFlightIsNotAFailure` / `TestCIFromChecksBlockedByOwner` | null conclusions are `run`, red still wins; `ACTION_REQUIRED` and Vercel team-invite links are `blocked`, real Vercel build failures stay red |
| `TestCIFromChecksDirtyEntries` | no name / no conclusion / no link: no panic, no invented verdict |
| `TestFailedChecksExtraction` / `TestWaitingOf` | the inline red list skips pending and owner-gated checks; who is waiting per row |
| `TestFilterRows` / `TestSortRowsBy` / `TestSortRowsByIsDeterministic` | buckets, default order, asc/desc, unknown values last, stable ties |
| `TestAttachActivity*` / `TestActivityQueryAliasesAndGuards` | alias batching (25 rows → 2 requests), unusable refs skipped, failure stays silent |
| `TestViewControlsAreWired` (`internal/ui`) | chips filter and header sort are wired in the page |
| `TestSummarize*` | summary buckets add up to open, including rows with partial errors |
| `TestUI*` (`internal/ui`) | offline embedded page, bilingual translation table (matching keys, no unused or hardcoded strings) and 中文 / EN toggle wiring, `/api/status` JSON + cache within interval, forced refresh, error/timeout paths, concurrent requests share one collection |
| `TestParseUIFlags*` / `TestRunUIServes*` | CLI flag parsing and validation, live server with a fake gh, cached status, refresh, graceful shutdown |
| `TestRunRebaseExitsThreeOnConflict` / `ExitsZeroOnSuccess` | real CLI exit codes |
| `TestCheckout*` | a real clone with `refs/pull/1/head`: fetched and checked out on `pr-1`, an existing `pr-1` updated instead of duplicated, dirty tree refused with no stash and no branch created, `upstream` fallback, missing ref keeps the git stderr, `--path` skips the search |
| `TestLocateRepo*` / `TestPRBranchName` / `TestLoadConfig` / `TestParseRefOrURL` | case-insensitive search, non-git directories ignored, two matches want `--path`, nothing found lists the roots; branch naming; optional config; PR URL form |
| `TestRunCheckout*` | CLI `--json` shape (four fields, pure stdout) and the refusal exit codes |
| `TestHasClaim` / `TestDiscoverFiltersAndSorts` / `TestDiscoverLabelQueriesMergeAndCap` | `/claim` token rules, claim by assignee or comment, linked-PR detection, merged30 ranking, label queries merged and capped |
| `TestDiscoverRepoFailureIsUnverified` / `TestDiscoverTimelineFailureMarksIssueUnverified` / `TestDiscoverMerged30SearchCap` / `TestDiscoverEmptyRepoResultSlicesAreNonNil` | repository-level isolation, per-issue unverified on a broken timeline, `1000+` cap, `[]` not `null` |
| `TestDiscoverJSONFieldCompatibility` / `TestDiscoverFieldValuesMatchIssueRadar` | the JSON keys and values issue-radar consumers rely on |
| `TestRunDiscoverTable` / `UnverifiedRepoIsIsolated` / `EmptyResult` / `LabelsAndLimit` / `JSONKeepsIssueRadarFields` / `UsageErrors` | CLI table and JSON, label dedupe, isolation, exit codes |
| `TestDiscoverViewIsWired` / `TestDiscoverJSONServesIssueRadarReport` / `TestDiscoverUsesItsOwnInterval` / `TestDiscoverAndStatusCachesAreIndependent` / `TestDiscoverUnavailableIsNotFound` / `TestDiscoverRouteIsGetOnly` / `TestDiscoverTimeoutKeepsJSONShape` | panel tab and `/api/discover`: report shape, cache per interval, forced refresh, 404 when disabled, GET-only, timeout body |
| `TestRunUIWiresTheDiscoverView` | the real CLI server serves `/api/discover` from a repository file and refreshes it |
