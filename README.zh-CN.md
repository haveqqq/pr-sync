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

需要先执行过 `gh auth login`。`pr-sync status` 是只读的。

## status

```
pr-sync status [--json] [--limit 50] [--no-color]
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

列：`REF`（`repo#number`）· `TITLE`（截断，按中日韩宽度计算）· `CONFLICT` · `CI`（`pass` / `fail` / `run` / `none` / `?`）· `REVIEW`（`approved` / `changes` / `required` / `none` / `?`）· `BEHIND`（提交数）· `UPDATED`。仅当 stdout 是终端时显示 ANSI 颜色；`--no-color` 与 `NO_COLOR` 可关闭。

单个 PR 查询失败不会隐藏其它行：该行保留，未知列显示 `?`，失败详情在底部汇总。

真实运行（2026-12-12，标题由表格自行截断）：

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
      "updated_at": "2026-12-12T15:14:08Z"
    }
  ],
  "errors": []
}
```

`behind` 计算不出来时为 `-1`（表格里显示 `?`）。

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
- 解冲突、merge、amend、修改 PR 描述——它只报告；
- 任何不带 `--lease` 的 `--force`。

集成测试**从不碰真实 PR**：它临时建一个 git 仓库和本地 bare remote，用 `url.*.insteadOf` 把 GitHub 形状的 `origin` 改写到本地路径，因此误推也出不了这台机器。

## 限制

- `rebase` 只从 `origin` 取 base。若 clone 的 origin 是你的 fork、base 在上游，请先 clone base 仓库，或自己加 `upstream` 并 fetch。
- `behind` 依赖 compare API（`repos/{repo}/compare/{base}...{head}`）：每个 PR 两次 `gh` 调用，消耗你自己的配额。几十个 PR 没问题。
- GitHub 的 `mergeable` 是惰性计算：刚更新的 PR 可能返回 `UNKNOWN`（显示 `?`），过几秒再跑。
- 状态是逐 PR 扇出（并发 4），不是单条 GraphQL——这正是单行失败不影响其它的原因。
- 旧版 Windows 控制台未启用 VT processing 时用 `--no-color`；Windows Terminal、git-bash、mintty 都正常。
- 无缓存：每次运行花费 `1 + 2N` 次 gh 调用。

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
| `TestCollect*` | 风险顺序、单 PR 失败隔离、`--json` 形状、`--limit` 透传 |
| `TestRunRebaseExitsThreeOnConflict` / `ExitsZeroOnSuccess` | 真实 CLI 退出码 |
