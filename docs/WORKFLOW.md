# 开发、派单、审查与回收流程

> 规则在 [AGENTS.md](../AGENTS.md)；本文件是操作手册。所有命令在 Windows PowerShell、macOS/Linux shell 中相同，
> 只需 Go、git ≥ 2.36、GitHub CLI（gh）。`devflow` = `go run ./tools/devflow`（在主 clone 或任一工作树中运行均可）。

## 0. 总览

```
Backlog ──可选 ready──▶ Ready ──assign──▶ Assigned ──start──▶ In Progress ──PR ready──▶ Review ──squash merge──▶ Done (关闭)
   ▲                                    │                   │    ▲                   │
   └──────── 依赖未满足 ◀── Blocked ◀────┴───────────────────┘    ├── 退回 draft ─────┘
                                                                 │                   ▼ (keep-open / needs-real-machine 且 L3 未勾选)
                                                                 └── 后续 PR ◀─── Merged (保持打开，不占机器名额) ──验收完成──▶ Done (关闭)
            Paused（handoff 后，等重新指派） · Cancelled（不做了：关闭 PR，cleanup 回收本机并删除已包含在 PR 中的残留远端分支，不改 Issue 状态）
            status:cleanup 留作识别旧任务；status:merged 用于等待后续 PR 或实机验收的任务。
```

| 迁移 | 谁 | 怎么做 | 检查 |
|---|---|---|---|
| → Backlog | 协调者 | 用“开发任务”表单或 `gh issue create` 建 Issue（自动带 `status:backlog`） | 表单必填项 |
| Backlog 或已解除阻塞的 Blocked → Ready | 协调者 | `devflow ready <n>` | 正文“前置依赖”中的 Issue 都已 Merged/Cleanup/Done |
| Backlog 或 Ready → Assigned | 协调者 | `devflow assign <n> -agent codex -machine m2` | 依赖已完成，且该机器持有的 Assigned+In Progress 任务 < 2 |
| Assigned → Assigned（改派未开工的任务） | 协调者 | 同上，换 `-agent`/`-machine` | origin 上没有同号任务分支；已开工的走 handoff |
| Assigned → In Progress | 任务负责人 | `devflow start <n>`（或 `-adopt <路径>`） | 标签指派给自己；origin 上没有同号分支；本机没有同号工作树 |
| In Progress → Review | 自动 | `gh pr ready`（Task status 工作流改标签） | CI 必须通过才能合并 |
| Review → In Progress | 自动 | `gh pr ready --undo` 退回草稿 | — |
| Review → Merged（保持打开） | 自动 | 带 `keep-open`、或带 `needs-real-machine` 且 PR 正文 L3 未勾选的 PR 合入 main（标 `status:merged`，不占机器名额；L3 未勾选留言“等待实机验收”） | 同仓库任务分支 |
| Merged → In Progress / Review | 自动 | 在 `status:merged` 的开放 Issue 上再开后续 PR 或标 ready（Task status 工作流切换） | Issue 未关闭 |
| Merged → Done（关闭） | 协调者 / 自动 | 实机验收完成后由协调者改为 `status:done` 并关闭；或移除 `keep-open` 后合并最终 PR 自动关闭 | — |
| Review → Done（关闭） | 自动 | GitHub 上 Squash Merge 入 main（Task status 工作流写 `status:done`、关闭 Issue 并留言） | 同仓库任务分支、无 `keep-open`、非未勾选的 `needs-real-machine`、无其他打开 PR、非 `blocked`/`cancelled` |
| 本机回收（不改 Issue 状态） | 任务负责人（在任务所在机器） | `devflow cleanup <n> -apply`（删除本机工作树/分支及已包含在 PR 中的残留远端分支并留言，评论失败不算清理失败） | PR 已合并（或已取消且 PR 关闭）、本地分支不含 PR 之外的提交、工作树干净 |
| 任意 → Blocked | 任何人 | 改标签 + 评论写清等待什么 | — |
| In Progress → Paused | 任务负责人 | `devflow handoff <n> -note "..."` | 已提交、已推送 |
| → Cancelled | 协调者 | 关闭 PR，改 `status:cancelled`，负责人 `devflow cleanup <n> -apply`（删除本机工作树/分支及已包含在 PR 中的残留远端分支，不改 Issue 状态） | PR 保留全部提交（`refs/pull/N/head`） |

## 1. 每台开发机的一次性准备

```powershell
git clone https://github.com/SamuelChung2010/MineGo.git "MineGo Launcher"   # 主 clone，永远停在 main
cd "MineGo Launcher"
gh auth login                                  # 浏览器里的验证码由本人输入
git config user.email "<GitHub 用户 ID>+<登录名>@users.noreply.github.com"   # 提交用 noreply 邮箱，不暴露个人邮箱
go run ./tools/devflow doctor -set-machine m2  # 记录机器 ID（本地文件 .devflow/machine，不进仓库）
```

把 `doctor` 打印的一行补进 [MACHINES.md](MACHINES.md)（通过一个小任务 PR）。每个 Agent 会话设置 `MINEGO_AGENT=<agent>`。
任务工作树默认放在主 clone 旁边的 `MineGo-worktrees/`，可用 `MINEGO_WORKTREES` 改。

## 2. 任务 Issue

每项任务包含的信息与存放位置（不要在两处重复维护）：

| 要求的字段 | 位置 |
|---|---|
| 唯一任务编号 | Issue 编号（分支、工作树、PR 都用它） |
| 所属阶段、优先级 | 标签 `phase:*`、`priority:*`，Milestone |
| 目标与范围、前置依赖、允许修改的文件、验收标准、必须执行的测试 | Issue 正文（表单各节） |
| 负责 Agent、执行机器 | 标签 `agent:*`、`machine:*` |
| 当前状态 | 标签 `status:*`（恰好一个） |
| Git 分支与工作树位置 | `devflow start` 写的开始记录评论 |
| 最近一次进度 | PR（draft 也算）的提交，以及负责人在 Issue 的进度评论 |
| 相关 PR、交接记录 | PR 正文 `Refs #N`；`devflow handoff` 的交接评论 |

任务粒度：一个 Agent 半天内能完成、能独立测试、修改的文件与同时进行的其他任务不重叠。

## 3. 派单（协调者）

派单前看：

1. **依赖**：Backlog 可直接派单。`assign` 和 `ready` 都检查前置依赖，只接受 merged、cleanup、done。已关闭但状态不符或已取消的依赖会列出编号，请逐项核实。Blocked 须先确认阻塞已解除，再执行 `devflow ready <n>`。
2. **文件冲突**：同时进行的任务，“允许修改的文件范围”不能重叠；共享契约的改动单独成任务先合并。
3. **机器**：在线吗（协调者在项目里能看到设备）、OS/CPU（[MACHINES.md](MACHINES.md)）、正在跑几个任务（默认上限 2，`assign` 检查）、
   需要真实 GUI 或 Minecraft 的任务（标签 `needs-real-machine`）只派给能跑的机器。
4. **Agent**：工具链、模型额度、擅长的任务类型（ROADMAP 的建议分工）；审核者与作者不同。
5. 不为凑并行数派发有依赖或冲突的任务。

```powershell
go run ./tools/devflow assign 12 -agent codex -machine m2
```

在已登录 gh 且配置好 origin 的云端仓库也可运行上述命令。若标签已写入但评论失败，重跑相同命令可补发开工说明。

## 4. 开发（任务负责人）

```powershell
cd "MineGo Launcher"                                  # 主 clone
go run ./tools/devflow start 12                      # 已设置 MINEGO_AGENT 和机器 ID
cd ..\MineGo-worktrees\012-work                       # 只在这里写
# ……实现、测试……
git add -- core/download
git commit -m "download: verify size before rename (#12)" -m "Reject truncated files before publishing them." -m "Agent: codex`nMachine: m2"
# 在工作树外准备改动说明和验证记录，先预览。长任务第一次提交后开草稿，短任务可去掉 -draft。
go run ./tools/devflow submit 12 -draft -title "校验下载文件大小" -changes-file ../changes.md -verification-file ../checks.md -dry-run
go run ./tools/devflow submit 12 -draft -title "校验下载文件大小" -changes-file ../changes.md -verification-file ../checks.md
# ……继续提交。保留草稿时每次加 -draft，在 PR 中填写最新验证结果……
go run ./tools/devflow submit 12                      # 推送并转正式，已正式则保持正式
```

- 在主 clone 设置机器 ID（首次运行 `go run ./tools/devflow doctor -set-machine m2`），每个会话设置
  `$env:MINEGO_AGENT = "codex"`，按实际身份替换。首次默认分支为 `task/012-work`，可加 `-slug download-engine`。
  工具自带工作树用 `go run ./tools/devflow start 12 -adopt <工作树路径>` 登记。
- 需要 main 的新改动时在任务分支执行 `git fetch origin`，成功后执行 `git merge origin/main`。
  遇到需要改共享契约或范围外文件时停下，在 Issue 写明（AGENTS.md §5、§10）。
- `submit` 检查任务号、已登记并锁定的工作树、分支、指派、机器、干净状态和相对 `origin/main` 的新提交。
  它只推送已检查的提交，不暂存、不提交、不强推、不合并。`-dry-run` 读取 GitHub 并预览，不推送或写入。
- 新 PR 可直接传 `-changes "改动说明" -verification "验证结果"` 或分别用上述文件参数。标题默认采用最近提交主题。
  验证写明平台、命令、结果及未执行原因，可复制模板的完整验证清单（含 `- [ ] L3 实机：` 行）据实勾选。
  用普通文字时保留未勾选的清单。共享契约写明批准位置，并给 PR 加 `shared-contract`。
- 已有 PR 时保留原题（可用 `-title` 更新结果）、改动说明、验证及审查记录，只刷新任务字段。
  新建用的说明和验证参数会被忽略，请在 PR 中直接编辑正文。推送后失败可原命令重跑，
  即使分支已推送也会继续。已关闭、已合并或匹配多个 PR 时停止，联系协调者核对。
- 换人或换机器前提交并推送，原负责人用 `go run ./tools/devflow handoff 12 -note "进度、下一步和问题"` 交接。
  协调者重新指派后，新负责人用 `go run ./tools/devflow start 12 -resume` 沿用原分支。

## 5. 审查与合并

1. 作者把 PR 标为 ready；CI 自动跑：格式、三平台 vet、`mygo vet`、导入规则、仓库检查、govulncheck、
   Linux+Windows 的 `go test -race`、6 个目标的交叉编译、PR 记录检查（分支名、`Refs #N`、Agent/Machine 行）。
2. 协调者指派一个**不同的** Agent 审查。审核者检查正确性、安全、兼容性、与 ARCHITECTURE/ADR 是否一致，
   在 PR 的“审查记录”写结论；需要修改时在 PR 评论，由作者改。
3. 集成负责人（项目负责人或其授权者）确认 CI 绿、审查记录在、无冲突，按 ROADMAP 的集成顺序 **Squash Merge**。
   Squash 提交标题用 PR 标题（`#12: download engine`）。
4. 合并后远程任务分支由 GitHub 自动删除；Task status 工作流不设 `concurrency` 组（避免等待中的合并事件被新事件取消），每次运行重新读取 PR 与 Issue 实时状态、分页查全仓库 PR，并在写入前再读一次 Issue；满足条件时把任务标为 `status:done`、关闭 Issue 并留言。
   以下情况不关闭：
   - Issue 带 `keep-open`：标 `status:merged` 并保持打开（不占机器名额）；后续再开 PR 时工作流可从 `status:merged` 切回 `status:in-progress` 或 `status:review`。
   - Issue 带 `needs-real-machine` 且 PR 正文模板项 `L3 实机` 缺失、未勾选或存在歧义（同时有勾选和未勾选）：标 `status:merged`、保持打开，并留言“等待实机验收”；验收完成后由协调者改为 `status:done` 并关闭。
   - 同一任务还有其他打开的 PR：保持打开并列出仍打开的 PR。
   - 状态是 `blocked` 或 `cancelled`：不改标签、不关闭，留言提醒协调者。
   过期非合并事件（PR 已非打开）和已被更晚合入 main 的 PR 取代的合并事件会被忽略；已关闭的 Issue 不会被改回；关单失败可直接重跑工作流。
5. 负责人在**任务所在机器**运行 `devflow cleanup 12 -apply`，删除本机工作树和分支（若仍存在且已包含在 PR 中的残留远端分支也会删除）并留一条清理评论（评论失败不算清理失败），不改 Issue 标签、不关闭 Issue。
   注意：升级到本流程后，各机器应先更新主 clone，避免旧版 `devflow cleanup` 临时改写已关闭 Issue 的标签。

合并后集成负责人在 main 上跑一次全局回归（CI 的 push 运行即是；需要实机的由 ROADMAP 的验收节点覆盖）。

## 6. 工作树生命周期

**一项任务 = 一个分支 = 一个工作树。** 命名：分支 `task/012-download-engine`，工作树 `MineGo-worktrees/012-download-engine`，PR `#12: …`。

开始（`devflow start` 自动完成）：确认已指派 → 检查本机分支与工作树 → fetch → 从 `origin/main` 建分支与工作树 →
`git worktree lock`（原因写任务号、Agent、机器）→ 推送分支（另一台机器从此能看到这个任务已被认领）→ Issue 写开始记录、改为 In Progress。

### 自动回收试点

成功执行 `start`、`assign` 后自动检查，也可从主 clone 运行 `go run ./tools/devflow cleanup -auto`。
默认只报告。检查失败不改变派单或开工结果。每次最多回收一个任务，只动本机，不删远程分支、不写 GitHub。
查看主 clone 的 `.devflow/cleanup.log`，按任务号、PR 号、提交、时间、耗时、目录是否丢失和结果排查。
PR=0 表示尚未确认 PR。某项失败会继续检查其他任务。

在 Windows 主 clone 用 PowerShell 设置本机开关，文件内容为单独一行 `on` 才启用。macOS 和 Linux 保持只报告。

```powershell
New-Item -ItemType Directory -Force .devflow | Out-Null
Set-Content .devflow/cleanup-auto on -Encoding ascii
go run ./tools/devflow cleanup -auto
Set-Content .devflow/cleanup-auto off -Encoding ascii
```

仅考虑新版 start 在默认目录创建并登记的工作树。旧记录、接管、外部路径、符号链接、目录联接和归属不明的锁均保留。
Issue 须关闭且为 `status:done`，同任务号没有打开的 PR，分支尖端与合入 main 超过 24 小时的 PR head 完全一致。
工作树不得有暂存、未暂存、未跟踪、忽略文件或进行中的 Git 操作。目录丢失时仍核验登记、锁、索引和提交。
删除前复核，目录存在时先用 Git 改名探测占用，失败时尝试恢复路径和锁。若恢复也失败，按日志核对路径。
改名不能发现所有编辑器里的未保存文本，离开前先保存、提交并推送。

### 手动回收

结束（`devflow cleanup` 自动检查）：

1. PR 已合并（取消的任务：PR 已关闭且 Issue 为 `status:cancelled`）。
2. 本地分支的提交等于 PR 的 head，或是它的祖先——**不用“是否是 main 的祖先”判断**：Squash Merge 后任务分支的提交不在 main 的历史里。
3. 工作树没有未提交或未跟踪的文件。
4. 不是当前目录，锁是本任务自己的。
5. 然后才 `git worktree remove`（不加 `--force`）、`git branch -D`（第 2 步已证明不会丢提交）、必要时删除远程分支，
   并在 Issue 留一条清理记录评论（评论失败不影响清理成功），不改 Issue 标签、不关闭 Issue。不满足任何一条就保留并说明原因。

**确认 Agent 已停止使用工作树**：cleanup 前，负责人结束该工作树中的 Agent 会话（Codex 归档对话前先推送）。

### 定期检查（每天开工前、每次合并后，协调者与各机器各跑一次）

```powershell
go run ./tools/devflow status          # 只读：工作树、任务分支、Issue、PR，列出问题和处理方法
go run ./tools/devflow prune           # 只读：git worktree prune 与 remote prune 的 dry-run
go run ./tools/devflow cleanup         # 只读：哪些任务可以安全回收、哪些不能及原因
```

`status` 将发现分为两类：**已交付，待本机回收**（`delivered, pending cleanup`，包括已关闭且为 `status:done` / 旧版 `status:merged` / `status:cleanup` 且本地提交已包含在 PR head 中的任务）与**需要人工核对**（包括 `waiting follow-up`：仍打开的 `status:merged` 任务；本地有超出已合并 PR head 的提交或无法确认包含关系的分支；仍打开的旧 `status:cleanup`；以及可 prune 的工作树、detached 工作树、没有任务的工作树、没有登记的任务分支、没推送的提交、
状态不一致的已合并分支、长时间没有提交的进行中任务、Issue 已关闭但分支还在、指派前就开工、工作树在错误的机器、
没有分支的进行中 Issue、不来自任务分支的 PR）。**先看报告，再执行清理**；prune 先 dry-run，确认后再 `prune -apply`。

## 7. 交接、暂停、失败与异常退出

| 情况 | 做法 |
|---|---|
| 换 Agent 或换机器 | 原负责人：提交（WIP 也提交，`wip(#12): …`）→ 推送 → `devflow handoff 12 -note "现状、下一步、已知问题"`。协调者 `devflow assign`。新负责人 `devflow start 12 -resume`（从推送的分支建新工作树）。 |
| 暂停 | 同交接，`-note` 写暂停原因；状态 Paused。 |
| 取消 | 协调者关闭 PR（提交保留在 PR 中）、标 `status:cancelled`；负责人 `devflow cleanup 12 -apply`。 |
| Agent 异常退出、会话丢失 | 新会话先读 AGENTS.md §0 与 Issue 评论；在原工作树 `git status`、`git log origin/<分支>..` 找回未推送成果，提交推送后继续或交接。**不要删除工作树再重来。** |
| 机器离线且有未推送成果 | 任务标 Blocked，等机器恢复；不要在另一台机器上并行重做同一任务。 |
| Agent 工具自动删除了工作树 | 已推送的成果在 origin；`devflow status` 会报告可 prune 的记录，先 `prune` dry-run 再 `-apply`，然后 `start -resume`。 |

## 8. main 的保护

仓库为私有、账号为 GitHub Free 时，GitHub 不提供私有仓库的分支保护和规则集（[GitHub Docs](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches)）。
2026-12-09 实测：创建规则集与读取分支保护都返回 HTTP 403（“Upgrade to GitHub Pro or make this repository public”）。
Phase 0 实际启用的设置见 [PHASE0-REPORT.md](PHASE0-REPORT.md)；无法启用的部分用以下等效流程：

- 只允许 Squash Merge，合并后自动删除分支（仓库设置，已启用）。
- 除首次初始化外，任何人不直接推送 main。`devflow status` 列出 origin/main 最近 100 个提交中既不是 Squash Merge
  产生（标题以 `(#PR号)` 结尾）、也没有 `Direct-Push-Approved: <理由>` trailer 的提交；集成负责人在每日检查中处理。
- 合并按钮只由集成负责人点；合并前核对 CI 绿与审查记录。
- 仓库公开或升级到 Pro 后，立即启用规则集：禁止 force push 与删除、要求 PR、只允许 Squash、要求 CI 检查（`Checks`、`Test (Linux)`、`Test (Windows)`、`Cross-build`、`Task record`）。
  规则写在 [.github/ruleset-main.json](../.github/ruleset-main.json)（尚未实际启用过），由项目负责人执行：
  `gh api -X POST repos/SamuelChung2010/MineGo/rulesets --input .github/ruleset-main.json`。

## 9. 吸取 Agent_Co-op 的教训

| 以前的问题 | 本项目的做法 |
|---|---|
| 工作树堆积 | 工作树只由 `devflow start` 创建或登记；合并后 `cleanup` 回收；`status` 每天列出已合并未回收、可 prune、无主工作树 |
| 废弃分支过多 | 只有 `task/NNN-slug` 一种分支；合并自动删远程分支；取消的任务关 PR 后回收；不建长期 `feature/*` 分支 |
| 任务归属不清 | 归属只看 Issue 标签（agent、machine、status）；`start` 拒绝未指派、他人已认领、已在别的机器推送的任务；一任务一写入者 |
| 开发状态不同步 | 状态只在 Issue/PR；开始/交接/合并/清理自动留言；draft PR 让进度可见；会话里的说法不算数 |
| 判断“已合并”出错 | Squash 后不看祖先关系，看 PR 是否合并、本地提交是否都在 PR 中 |
| 规则太重没人遵守 | 一个 Go 工具、四个常用命令；文档只写必要规则 |
