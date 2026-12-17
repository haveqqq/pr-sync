# pr-sync

[English](README.md) | 简体中文

在一个终端里维护多个在途 PR。

八个 PR 同时开着，就意味着要跑八次 `gh pr view` 才能回答同样的四个问题：有没有冲突、CI 红没红、有没有人要求修改、落后 base 多少提交。`pr-sync status` 用一张排好序的表把它们一起答了；`pr-sync rebase` 把某个 PR 更新到最新，而且**永远不会发出裸的 `git push --force`**。

- Go 1.22+，单个静态二进制，无运行时依赖。
- GitHub 访问全部走你本机**已登录**的 `gh`——它自己不管 token。
- 磁盘上只依赖 `git` 和 `gh`。

## 安装

```sh
GOPROXY=https://goproxy.cn,direct GOSUMDB=sum.golang.google.cn \
  go build -o dist/pr-sync.exe ./cmd/pr-sync
# 或者
go install github.com/haveqqq/pr-sync/cmd/pr-sync@latest
```

需要先执行过 `gh auth login`。`pr-sync status`、`pr-sync discover` 与 `pr-sync ui` 都是只读的。

## status

```
pr-sync status [--json] [--limit 50] [--no-color] [--filter 档位] [--sort 列] [--desc]
```

当前 gh 账号下每个 open PR 一行（`gh search prs --author @me --state open`），按风险排序：

| 顺序 | 风险 | 含义 |
|------|------|------|
| 1 | `CONFLICT` | 分支与 base 冲突 |
| 2 | `fail`（CI） | 至少一个检查失败 |
| 3 | `changes` | 有人要求修改 |
| 4 | behind > 0 | base 有该 PR 没有的提交 |
| 5 | waiting | 其它，包括“等待评审” |
| 最后 | unverified | 该 PR 查询本身失败 |

同一档内按落后提交数、更新时间、ref 名依次排序，多次运行结果稳定。

### CI 判据

`statusCheckRollup` 不是“有一条红就算失败”的平表，判法与 GitHub 对齐：

| `CI` | 含义 |
|------|------|
| `pass` | 所有被判定检查都通过 |
| `fail` | 有检查失败、超时或启动失败 |
| `blocked`（`blocked_by_owner`） | 唯一的红是别人的动作：`ACTION_REQUIRED`（首次贡献者 CI 等维护者批准）或第三方授权门 |
| `run` | 检查排队中、运行中，或还没有 conclusion |
| `none` | 该 PR 完全没有检查 |
| `?` | rollup 解码失败 |

- 检查按名字分组（StatusContext 用 `context`，两者都没有的条目单独一组），**只取每个名字最新的一轮**，重跑会取代被它顶掉的旧轮；有时间戳（`completedAt` / `startedAt`）按时间比，没有就取列表中靠后的那条。
- `CANCELLED` / `STALE` 的一轮永远不算红。
- `conclusion` 为空 / null，或 `status` 不是 `COMPLETED`，都算 `run`，不算 `fail`。
- 优先级：`fail` → `blocked` → `run` → `pass`；红项压过一切，授权门压过“还在跑”，因为干等不会自己解除。
- Vercel 检查失败、但链接指向 `vercel.com/git/authorize?team=…`（团队授权页）时按 `blocked` 处理，不算我们代码红。
- 缺 `name`、缺 `conclusion`、缺链接的条目都被容忍：不会 panic，也不会凭空造结论；但无名红项仍然会让该 PR 变红。

### 在等谁

`WAITING` 与 `LAST` 两列排在 `BEHIND` 与 `UPDATED` 之间：

- `WAITING`——下一步该谁动：`you`（冲突 / CI 红 / 有人要求修改，都在我们这边）· `maintainer`（等评审，或等维护者/第三方授权）· `ci`（检查还在跑）· `nobody`（没人等）· `?`（查询失败）。
- `LAST`——该 PR 最新的一条评论或评审（作者 + 多久之前），没有则为 `-`。

`--filter` 只保留一个档位（`all`、`conflict`、`ci-failing`、`changes-requested`、`behind`、`waiting`、`unverified`）；`--sort repo|number|updated|behind [--desc]` 按列排序而不是按风险顺序。未知值（`behind ?`、没有更新时间）在升降序里都沉底，同值按 ref 名兜底，所以两个方向都稳定；汇总行描述的是剩下的行。`--filter` 对 `--json` 同样生效，`--sort` 只影响表格。

列：`REF`（`repo#number`）· `TITLE`（截断，按中日韩宽度计算）· `CONFLICT` · `CI`（`pass` / `fail` / `run` / `none` / `?`）· `REVIEW`（`approved` / `changes` / `required` / `none` / `?`）· `BEHIND`（提交数）· `WAITING`（`you` / `maintainer` / `ci` / `nobody` / `?`）· `LAST`（最新评论/评审的作者与时间）· `UPDATED`。仅当 stdout 是终端时显示 ANSI 颜色；`--no-color` 与 `NO_COLOR` 可关闭。

单个 PR 查询失败不会隐藏其它行：该行保留，未知列显示 `?`，失败详情在底部汇总。

真实运行（2026-12-17，标题由表格自行截断）：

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

`--json` 输出同样的数据，不做格式化：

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

`behind` 计算不出来时为 `-1`（表格里显示 `?`）。

每行还带有 `head_branch` 与 `checks`（`statusCheckRollup` 的逐项明细：CheckRun 用 `name`，StatusContext 用 `context`，并附带状态与链接），`pr-sync ui` 用它们显示分支名和可展开的 CI 明细，此外还有：

| 字段 | 含义 |
|------|------|
| `risk` | 该行所属档位（`conflict`、`ci-failing`、`changes-requested`、`behind`、`waiting`、`unverified`） |
| `waiting_on` | `author` / `maintainer` / `ci` / `nobody` / `unknown` |
| `last_actor`、`last_event`、`last_activity_at` | 最新一条评论（`comment`）或评审（`review`）的作者与时间，没有则省略 |
| `failed_checks` | `[{"name": …, "url": …}]`，按上面的判据筛出的红项，面板用它做行内列表 |

活动信息来自 `gh api graphql` 的批量查询：每 20 个 PR 一次请求，不是每个 PR 一次；该请求失败时字段留空，其它一切照旧——它只是信息增强，不参与判据。

## discover

```
pr-sync discover [--repos FILE] [--label L1,L2] [--limit N] [--json] [--no-color]
```

在关注仓库列表里找值得认领的 issue。对 `--repos`（默认 `repos.txt`，每行一个
`owner/name`，`#` 起注释）里的每个仓库，它读取最新的 open issue（`--limit`，
默认 30，`sort:updated-desc`），用 search API 统计近 30 天合并的 PR 数，并把每
个 issue 归类：

- **已认领**——有 assignee，或某条评论里出现 `/claim` 词元（大小写不敏感，且
  前后不紧邻字母、数字或 `_`，因此 `/claimed`、`/claiming`、`example.com/claim`
  都不算）；
- **有关联 PR**——timeline 里有指向 pull request 的 `cross-referenced` 事件
  （指向普通 issue 的交叉引用不算）；
- **可处理**——以上两者都不满足。

可处理 issue 按近 30 天合并数（`MERGED30`，受 search API 1000 条结果窗口限制）
排序，平局按最近更新时间，再按仓库与编号。`--label` 可重复，也可用逗号分隔多
个标签；issue 命中其中任意一个标签即算匹配。

```
$ pr-sync discover --repos repos.txt
REPO#NUM          AGE   COMMENTS  MERGED30  LABELS             TITLE                     REASON
acme/widgets#12   3h    4         12        good-first-issue   panel: sort chips         unclaimed; no linked PR; 12 merged PRs in 30d; updated 3h ago
acme/widgets#11   2d    4         5         help-wanted        docs: retry policy        unclaimed; no linked PR; 5 merged PRs in 30d; updated 2d ago
```

表格列为 `REPO#NUM / AGE / COMMENTS / MERGED30 / LABELS / TITLE / REASON`；
表格下方一行汇总「可处理 / 已跳过 / 待核实 issue / 待核实仓库」。

`--json` 输出结构化报告而非表格。字段名保持 issue-radar 的命名，已有消费者
可直接迁移：

| 字段 | 含义 |
|------|------|
| `generated_at`、`options` | 扫描时间与被回显的 `labels` / `limit` / `window_days` |
| `repos[]` | 每仓库：`status`（`ok` / `unverified`）、`merged30`、`merged30_capped`、`issues_scanned`、`actionable`、`skipped`、`unverified_issues`、`error` |
| `issues[]` | 可处理项（含排名）：`rank`、`repo`、`number`、`title`、`url`、`comments`、`comments_truncated`、`labels`、`assignees`、`merged30`、`score`、`reason`、`reasons`、`updated_at` |
| `skipped[]` | 被过滤项，带 `claimed`、`claim_source`（`assignee` / `/claim`）、`claimed_by`、`has_linked_pr`、`linked_prs[]`（`repo`、`number`、`title`、`url`、`state`、`merged`） |
| `errors[]` | 仓库级失败，形如 `{repo, error}` |

单个仓库失败（404、限流、timeline 坏了）被隔离：它在 `repos` 与 `errors` 里变成
`unverified`，其余扫描照常完成，退出码仍为 0，一条坏数据不会掩盖其它结果。单个
issue 的 timeline 读不到时，它会以 `unverified` 出现在 `skipped` 里。

开销：每个仓库 1 次 `search/issues` + 1 次 `issue list`（每多一个标签多一次
issue list），每个被检查的 issue 1 次 timeline 请求。全程只读，走你本机的 `gh`。

### 从 issue-radar 迁移

issue-radar 的扫描能力已并入这里；那个仓库保留原有 tag 与 release，不再加新功能。

| issue-radar | pr-sync |
|-------------|---------|
| `issue-radar scan --repos FILE ...` | `pr-sync discover --repos FILE ...` |
| `issue-radar scan --json` | `pr-sync discover --json` |
| `issue-radar ui --repos FILE` | `pr-sync ui --repos FILE` |
| `GET /api/report` | `GET /api/discover` |
| `POST /api/refresh` | `GET /api/discover?refresh=1` |

参数名、`repos.txt` 格式、JSON 字段均未变；`--repos` 默认仍是 `repos.txt`，
`--label` / `--limit` 语义相同。差别只有命令名与面板形态：discover 现在是
pr-sync 面板里与 PR 列表并列的一个页签，而不是单独一个页面。

## ui

```
pr-sync ui [--port 8787] [--host 127.0.0.1] [--limit 50] [--interval 30s]
            [--repos FILE] [--label L1,L2] [--discover-limit 30]
```

在 `status` 同一份采集结果之上提供一个本地只读面板。默认只绑定回环地址，启动时打印可直接点开的地址：

```
$ pr-sync ui
pr-sync ui: http://127.0.0.1:8787 (limit 50, interval 30s) - Ctrl+C to stop
```

- `GET /`——内嵌单页（无 CDN、无框架、离线可用）：顶部是 open / conflict / CI failing / changes requested / behind / waiting 汇总 chips（有查询失败时多一个 unverified），下面按与 `status` 相同的风险顺序（冲突 → CI 失败 → changes → behind → 等待 → unverified）每个 PR 一张卡片。卡片包含 PR 链接、head 分支、冲突/CI/评审/behind/**等待**徽章、最后一条评论/评审与更新时间；CI checks 可展开查看逐项明细，红项还会在行内直接列出（最多 3 个名字 + 「+N」，每个名字链到自己的 `detailsUrl`）。查询失败的 PR 以 `unverified` 保留并显示错误文本。
- chips 是可点的筛选按钮：点一次只看该档位，再点一次取消（`待处理` 永远显示全部）。列表上方有排序条（仓库 / PR 号 / 最后更新 / 落后），点击在升序 → 降序 → 默认风险顺序之间循环，当前列与方向有明确标记（`aria-sort` + 箭头）。这两种交互都只用页面里已有的数据，点击不产生任何请求，也不影响轮询间隔。
- `GET /api/status`——JSON 的 `prs` / `errors` 与 `status --json` 同构，额外带 `generated_at`、`summary`、`interval_seconds`。服务端缓存最近一次采集结果：`--interval` 内重复请求不会再次调用 `gh`；`GET /api/status?refresh=1` 强制立即重采。
- `POST /api/refresh`——强制立即重采（页面上的 Refresh 按钮）。
- 页面每隔 `--interval` 轮询 `/api/status`，显示上次更新时间，跟随 `prefers-color-scheme` 深浅色，窄屏可用。
- 中英双语：右上角的 中文 / EN 切换会就地重渲染全部文案（标题、chips、徽章、tooltip、空态、错误条），不重新请求接口，并把选择记在 `localStorage`。首次访问按浏览器语言决定（中文→中文，其余→英文），同时同步 `<html lang>`。文案表以 JSON 内嵌在页面里，仍然零额外请求、零依赖。
- PR 列表拉取失败（例如 `gh` 未登录）时，`/api/status` 返回 `502` 与 `{"error": "..."}`，页面显示错误；空结果返回 `{"prs": []}` 并显示空态。失败的采集在 `--interval` 内同样被缓存，避免反复打爆 `gh`。
- 第二个页签 **发现 issue** 展示 `discover` 扫描：可处理 issue 卡片（按排名顺序，带更新时间、评论数与近 30 天合并徽章、标签与原因行）、扫描失败的仓库，以及一张逐仓库表（`status`、`merged30`、已扫描 / 可处理 / 已跳过）。`GET /api/discover` 返回与 `discover --json` 相同的报告；`GET /api/discover?refresh=1` 强制重新扫描。扫描只在首次打开该页签时触发，页面加载时不会执行；它的缓存与 PR 采集分开（`DiscoverInterval`，默认 5 分钟），所以页签长开也不会反复打 GitHub API。`--repos` 指定仓库列表（默认 `repos.txt`），`--label` 与 `--discover-limit` 对应 `discover`。缺 `repos.txt` 只关掉这个页签（启动行显示 `discover off`），其余功能照旧。
- `--limit` 语义与 `status` 相同；`--host` / `--port` 指定监听地址（`--port 0` 自动选空闲端口）。采集有内部超时上限，每个请求也有自己的超时。
- 不做登录鉴权、多用户或任何 PR 操作，设计上只应在回环地址使用。Ctrl+C 优雅退出。

## checkout

```
pr-sync checkout <owner/repo#n | PR URL> [--repos-root DIR] [--path DIR] [--json]
```

一条命令从「想起仓库在哪」到「PR 代码已在本地」——不用 `cd`，也不用 `gh pr checkout`。

1. 找 clone：`--path DIR` 优先。否则在每个 `--repos-root`（默认 `D:/github`，或下面配置文件里的 `repos_root`）下只看一层，找目录名与仓库名大小写不敏感匹配的 git 工作区。命中两个直接报错并列出两个路径（请用 `--path`）；一个都没有则列出搜索过的根目录。
2. 在任何 fetch 之前先拒绝脏工作区（含未跟踪文件）。pr-sync 永不 stash。
3. `git fetch --no-tags origin refs/pull/<n>/head`；`origin` 取不到该 ref 时再用 `upstream` 重试（fork clone 的 PR ref 在 upstream）。全程不经过 `gh`，不需要额外登录态。
4. `git checkout -B pr-<n> FETCH_HEAD`：本地已有同名 `pr-<n>` 时更新到新 head，而不是因重名失败。
5. 打印仓库绝对路径、分支名、HEAD 短 sha 与下一步。

```
$ pr-sync checkout cli/cli#9000 --repos-root D:/demo
repo:   D:/demo/cli
$ git fetch --no-tags origin refs/pull/9000/head
$ git checkout -B pr-9000 FETCH_HEAD
branch: pr-9000
head:   cc36d32a (origin)
next:   pr-sync rebase cli/cli#9000 --repo D:/demo/cli   # 与 base 冲突时
```

也接受浏览器地址栏里直接粘贴的 PR URL：`pr-sync checkout https://github.com/cli/cli/pull/9000`。

`--json` 只输出四个稳定字段，stdout 保持可解析：

```json
{
  "repo_path": "D:/demo/cli",
  "branch": "pr-9000",
  "head_sha": "cc36d32a212a2b8b6611fb73549fe6d04fb6ec38",
  "remote": "origin"
}
```

`head_sha` 是完整 commit id；文本输出里是缩写。

配置文件可选，且只在既没有 `--path` 也没有 `--repos-root` 时才读——`<用户配置目录>/pr-sync/config.json`（Windows 上是 `%AppData%\pr-sync\config.json`）：

```json
{"repos_root": "D:/github"}
```

失败信息会指明下一步：找不到 clone 列出搜索过的根目录；两个远端都没有该 PR ref 时保留 git stderr 原文；工作区脏时点名仓库与改动路径数，并请你自行 commit 或 stash。`checkout` 不推送、不 stash、不 merge——与 `rebase` 同一套护栏。退出码：`0` 成功 · `1` 拒绝或失败 · `2` 用法错误。

## rebase

```
pr-sync rebase <owner/repo#n> [--repo PATH] [--dry-run] [--yes]
```

按顺序执行，**任何写入之前**先检查所有前置条件：

1. `gh pr view`——PR 必须是 open，且作者是当前 `gh` 用户。
2. 本地仓库必须是真实 worktree、处于某个分支（不能 detached）、索引与工作区干净，且 `origin` 必须是该 PR 的仓库或 head fork。
3. `git fetch --no-tags origin <base>`，再 `git fetch --no-tags origin <head>`——第二次 fetch 是给 `--force-with-lease` 提供期望值。
4. 切到 PR 分支（本地没有就从 `origin/<head>` 用 `--track` 创建）。
5. `git rebase origin/<base>`。
6. 冲突：`git rebase --abort`，列出冲突文件，退出码 **3**，不推送。
7. 成功：`git push --force-with-lease origin <head>`。代码中**不存在**裸的 `git push --force`。

`--dry-run` 打印所有命令但一条都不执行；只读检查仍会跑，所以计划是真实的：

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

不加 `--dry-run` 时需要确认：`--yes` 跳过询问；没有 `--yes` 且没有可交互终端时，pr-sync 会在动分支之前拒绝。

```
$ pr-sync rebase CornerstoneCode/heypocket-to-obsidian#19 --dry-run
error: CornerstoneCode/heypocket-to-obsidian#19 is authored by "CornerstoneCode", not the current user "haveqqq"
```

退出码：`0` 成功 · `1` 拒绝或失败 · `2` 用法错误 · `3` rebase 冲突（已 abort，未推送）。

## sync-fork

```
pr-sync sync-fork [--repo PATH] [--branch BRANCH] [--dry-run] [--yes]
```

1. `gh api repos/{owner}/{repo}`——必须是带 parent 的 fork。
2. 缺失时按 parent 添加 `upstream` remote（已有但指向别处则拒绝）。
3. `git fetch --no-tags upstream`。
4. 把本地分支（`--branch`，默认 fork 的默认分支）快进到 `upstream/<branch>`；本地已分叉则拒绝，不重写。
5. `git push --force-with-lease origin <branch>`。

默认 dry-run：没有 `--yes` 什么都不改，只打印。

## 安全

以下情况 pr-sync 会**明确拒绝**，而不是“聪明地”处理：

- 不是你写的 PR，或已不再 open；
- detached HEAD、脏工作区，或 `origin` 既不是 PR 仓库也不是 head fork；
- 非交互 shell 中没有 `--yes` 的任何推送；
- 在本地改动之上切分支（`checkout` 拒绝脏工作区，绝不替你 stash）；
- 解冲突、merge、amend、修改 PR 描述——它只报告；
- 任何不带 `--lease` 的 `--force`。

集成测试**从不碰真实 PR**：它临时建一个 git 仓库和本地 bare remote，用 `url.*.insteadOf` 把 GitHub 形状的 `origin` 改写到本地路径，因此误推也出不了这台机器。

## 限制

- `rebase` 只从 `origin` 取 base。若 clone 的 origin 是你的 fork、base 在上游，请先 clone base 仓库，或自己加 `upstream` 并 fetch。
- `behind` 依赖 compare API（`repos/{repo}/compare/{base}...{head}`）：每个 PR 两次 `gh` 调用，消耗你自己的配额。几十个 PR 没问题。
- GitHub 的 `mergeable` 是惰性计算：刚更新的 PR 可能返回 `UNKNOWN`（显示 `?`），过几秒再跑。
- 状态是逐 PR 扇出（并发 4），不是单条 GraphQL——这正是单行失败不影响其它的原因。
- 旧版 Windows 控制台未启用 VT processing 时用 `--no-color`；Windows Terminal、git-bash、mintty 都正常。
- `status` 无缓存：每次运行花费 `1 + 2N + ceil(N/20)` 次 gh 调用（列表 1 次、每个 PR 两次 PR/compare、每 20 个 PR 一次批量 GraphQL 取最后评论/评审）；`ui` 会把最近一次采集结果缓存 `--interval`，期间页面与 API 请求不再产生 gh 调用。
- `checkout` 按目录名找 clone：磁盘上改过名的 clone 需要 `--path`。它不校验 PR 是否 open，只取 head——不取 base、不推送、不 rebase。
- `ui` 返回与 `status` 相同的逐 PR 数据（外加 `head_branch` 与 `checks`）；CI 明细来自同一份 `statusCheckRollup`，查询失败的 PR 没有 checks 可展开。
- `discover` 每个 issue 只读一页 timeline（100 个事件）与 `gh issue list` 附带的首页评论（100 条）：超出一页的 `/claim` 或关联 PR 看不到；近 30 天合并数在超过 search API 1000 条结果窗口后不再可验证（`merged30_capped`，表格显示 `1000+`）。

## 测试

```sh
go test ./...
gofmt -l . && go vet ./...
```

纯逻辑：PR 引用解析、remote URL 解析、CI/评审/冲突分类、风险排序与平局规则、compare 解码、相对时间、表格宽度与截断。

集成（只用临时仓库和 bare remote）：

| 测试 | 断言 |
|------|------|
| `TestRebaseClean` | 干净 rebase 落到 bare remote，推送使用 `--force-with-lease` |
| `TestRebaseConflict` | 冲突 abort、工作区恢复、列出文件、远端未变 |
| `TestRebaseDirtyWorktree` | 脏工作区在 fetch/rebase/push 之前被拒绝 |
| `TestRebaseDryRun` | 打印命令，本地与远端 ref 均不变 |
| `TestRebaseRefusesDetachedHEAD` / `RefusesForeignPR` / `RefusesWrongRepository` / `RefusesNonInteractiveWithoutYes` / `AcceptsForkCloneOrigin` | 各道防线 |
| `TestSyncFork*` | dry run 无副作用；apply 快进并推送；非 fork 与已分叉分支被拒绝 |
| `TestCollect*` | 风险顺序、单 PR 失败隔离、`--json` 形状、`--limit` 透传、`head_branch` / `checks`、批量活动请求只发一次、`waiting_on` / `failed_checks` |
| `TestCIFromChecksNewestRunPerNameWins` | 被取代的 `CANCELLED` 轮不算红、重跑取代旧轮、`STALE` 忽略 |
| `TestCIFromChecksInFlightIsNotAFailure` / `TestCIFromChecksBlockedByOwner` | 空 conclusion 算 `run`、红项优先；`ACTION_REQUIRED` 与 Vercel 授权链算 `blocked`，真实 Vercel 构建失败仍算红 |
| `TestCIFromChecksDirtyEntries` | 缺 name / 缺 conclusion / 缺链接：不 panic，不编造结论 |
| `TestFailedChecksExtraction` / `TestWaitingOf` | 行内红项列表排除 pending 与授权门；每行的等在谁 |
| `TestFilterRows` / `TestSortRowsBy` / `TestSortRowsByIsDeterministic` | 档位筛选、默认顺序、升降序、未知值沉底、平局稳定 |
| `TestAttachActivity*` / `TestActivityQueryAliasesAndGuards` | 别名批量（25 行 → 2 次请求）、非法 ref 跳过、失败静默 |
| `TestViewControlsAreWired`（`internal/ui`） | 页面里 chips 筛选与表头排序确实接上 |
| `TestSummarize*` | 汇总各档之和等于 open，包含只丢失单项信息的错误行 |
| `TestUI*`（`internal/ui`） | 离线内嵌页、中英文案表（键一致、无未用键、无漏翻硬编码）与 中文 / EN 切换入口、`/api/status` JSON 与 interval 内缓存、强制刷新、错误/超时路径、并发请求只采集一次 |
| `TestParseUIFlags*` / `TestRunUIServes*` | CLI 参数解析与校验、接假 gh 的真实服务、缓存状态、刷新、优雅退出 |
| `TestRunRebaseExitsThreeOnConflict` / `ExitsZeroOnSuccess` | 真实 CLI 退出码 |
| `TestCheckout*` | 真实 clone + `refs/pull/1/head`：fetch 后检出到 `pr-1`；已有 `pr-1` 被更新而非重复创建；脏工作区被拒绝且不 stash、不建分支；`upstream` 兜底；缺 ref 保留 git stderr；`--path` 跳过搜索 |
| `TestLocateRepo*` / `TestPRBranchName` / `TestLoadConfig` / `TestParseRefOrURL` | 大小写不敏感搜索、非 git 目录忽略、两个候选要求 `--path`、找不到时列出根目录；分支命名；可选配置；PR URL 形式 |
| `TestRunCheckout*` | CLI `--json` 形状（四个字段、stdout 纯净）与拒绝路径退出码 |
| `TestHasClaim` / `TestDiscoverFiltersAndSorts` / `TestDiscoverLabelQueriesMergeAndCap` | `/claim` 词元规则、assignee 与评论认领、关联 PR 识别、merged30 排序、多标签查询合并与截断 |
| `TestDiscoverRepoFailureIsUnverified` / `TestDiscoverTimelineFailureMarksIssueUnverified` / `TestDiscoverMerged30SearchCap` / `TestDiscoverEmptyRepoResultSlicesAreNonNil` | 仓库级错误隔离、timeline 失败的单 issue 待核实、`1000+` 上限、`[]` 而非 `null` |
| `TestDiscoverJSONFieldCompatibility` / `TestDiscoverFieldValuesMatchIssueRadar` | issue-radar 消费者依赖的 JSON 键与取值 |
| `TestRunDiscoverTable` / `UnverifiedRepoIsIsolated` / `EmptyResult` / `LabelsAndLimit` / `JSONKeepsIssueRadarFields` / `UsageErrors` | CLI 表格与 JSON、标签去重、错误隔离、退出码 |
| `TestDiscoverViewIsWired` / `TestDiscoverJSONServesIssueRadarReport` / `TestDiscoverUsesItsOwnInterval` / `TestDiscoverAndStatusCachesAreIndependent` / `TestDiscoverUnavailableIsNotFound` / `TestDiscoverRouteIsGetOnly` / `TestDiscoverTimeoutKeepsJSONShape` | 面板页签与 `/api/discover`：报告形状、按 interval 缓存、强制刷新、未启用时 404、仅 GET、超时响应体 |
| `TestRunUIWiresTheDiscoverView` | 真实 CLI 服务从仓库文件提供 `/api/discover` 并可强制刷新 |
