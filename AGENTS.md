# AGENTS.md —— MineGo 开发规范（所有 Agent 必须遵守）

适用于 Claude、Codex、Antigravity、MiniMax 以及参与开发的人。本文件是规则的唯一来源；
`CLAUDE.md` 只引用本文件。与任务 Issue 冲突时，以本文件为准并在 Issue 中提出。

## 日常操作速查

1. 按 §0 读完任务与评论。核对 `status:assigned`、`agent:` 和 `machine:`，设置 `MINEGO_AGENT`，用 `devflow start` 开工。
   已有工具工作树时立即用 `-adopt` 登记。主 clone 保持在 main，只在自己的任务工作树写入。
2. 只改 Issue 允许的文件。共享契约先取得协调者在 Issue 中的同意，PR 加 `shared-contract`。受阻按 §10 报告。
3. 按 Issue 测试，如实记录验证级别。每完成一步和停下前都要提交、推送。用 `devflow submit` 提交 PR，
   长任务首次提交后先加 `-draft`，完成时去掉。命令和示例见 [WORKFLOW §4](docs/WORKFLOW.md#4-开发任务负责人)。
4. 禁止泄露凭据、强推、改写已推送历史或丢弃未保存成果（§4、§9）。开发 Agent 不合并 PR。
   按 §6 留独立审查记录，每次合并须经项目负责人批准。

## 0. 开工前先读（新会话、上下文压缩后、跨机器接手时都按这个顺序）

1. 本文件。
2. 你的任务 Issue（目标、范围、依赖、允许修改的文件、验收标准、必须执行的测试）及其全部评论
   （开始记录、交接记录、协调者的说明）。
3. [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) 中与任务有关的模块，以及要实现的包的 `doc` 注释（契约写在代码里）。
4. 需要时再读：[docs/WORKFLOW.md](docs/WORKFLOW.md)（流程与命令）、[docs/TESTING.md](docs/TESTING.md)（验证级别）、
   [docs/decisions/](docs/decisions/)（已做的决定）、[research/HANDOFF.md](research/HANDOFF.md)（源码审计结论，
   复用清单编号 A1–A18、B1–B14、C1–C12，测试编号 T01–T38）。

不要凭记忆或别的会话的说法行事：仓库和 Issue 里没写的，就是没决定。

## 1. 项目与当前阶段

MineGo Launcher：轻量、跨平台、开源的 Minecraft Java 版启动器，体验向 PCL 看齐。Go 1.27.4 +
MyGo v1.0.0-beta.15 原生 UI（锁定版本，升级须项目负责人批准并附 ADR），独立维护的 MineGo Core。首个 Alpha 目标 2026-12-11 下午
（Asia/Singapore）。路线与任务见 [docs/ROADMAP.md](docs/ROADMAP.md)。

## 2. 信息的唯一权威来源

| 信息 | 唯一来源 | 不要放在 |
|---|---|---|
| 任务的目标、范围、验收标准 | 任务 Issue 正文 | 会话、私人笔记 |
| 任务状态、负责 Agent、执行机器 | Issue 标签 `status:*`、`agent:*`、`machine:*` | Issue 正文、文档 |
| 进度、开始/交接/清理记录 | Issue 评论（devflow 自动写入）与 PR | 会话 |
| 代码变更与审查记录 | PR | 会话 |
| 开发规范 | 本文件 | 各 Agent 自己的规则文件 |
| 架构与模块契约 | docs/ARCHITECTURE.md + 各包 doc 注释 | Issue |
| 重要决定及理由 | docs/decisions/（ADR） | 会话 |
| 阶段计划、Alpha 范围 | docs/ROADMAP.md（计划，不含实时状态） | — |
| 开发机信息 | docs/MACHINES.md | — |
| 审计结论与测试证据 | research/（只读归档） | — |

实时状态只存在于 GitHub Issues/PR。文档描述规则和计划，不记录“谁正在做什么”。

## 3. 任务与写入权

- **一个任务 = 一个 Issue = 一个分支 `task/NNN-slug` = 一个工作树 = 一个写入负责人。** NNN 是 Issue 编号补零到三位。
- 只做 `status:assigned` 且 `agent:` 与 `machine:` 都匹配的任务。`devflow start` 检查指派，从最新的 `origin/main`
  建分支和工作树、锁定工作树、推送分支占位、在 Issue 写开始记录。禁止手工 `git worktree add`。
- Agent 工具自建的隔离工作树须用 `start -adopt` 登记并复用，不要再建第二个（§11）。
- 别的 Agent 可以审查、提建议（在 PR 或 Issue 评论），**不得写入**你的任务分支或工作树。
- 两台机器各自维护独立 clone，只通过 GitHub 同步。不要复制、共享或同步正在使用的工作树或 `.git` 目录。
- 主 clone 永远停在 `main`，只用于 fetch、运行 devflow、开新工作树。不在 `main` 上提交。
- 迁移任务（换 Agent 或换机器）：原负责人先用 `devflow handoff` 留交接说明（要求已提交、已推送，
  然后移除本机工作树）；协调者重新指派后，新负责人用 `start -resume` 接手。交接完成前新负责人不得写入。
- 停下前、上下文快用完前、每完成一个可工作的步骤后：提交并 `git push`。没推送的成果对另一台机器不存在。

## 4. Git 规则

- 提交信息：`<范围>: <做了什么> (#NNN)`，英文、祈使句、≤72 字符。
  正文写原因。末尾加两行 trailer：`Agent: codex`、`Machine: m2`。
- PR 标题：`#NNN: <结果>`。正文用模板，写 `Refs #NNN`（**不用** Closes/Fixes：最终 PR 合并后由 Task status 工作流自动关闭；合并后还有步骤的任务打 `keep-open`，需实机验收的打 `needs-real-machine`）。
- 短任务可直接开正式 PR。长任务第一次提交后就开草稿，让协调者看到进度，完成后转正式。草稿跳过主要 CI。
- 合并一律 **Squash Merge**，由集成负责人或项目负责人执行。合并后远程分支自动删除，Task status 工作流自动标为 `status:done` 并关闭 Issue（带 `keep-open`、或带 `needs-real-machine` 且 PR 正文 L3 未勾选时标 `status:merged` 并保持打开；仍有打开的 PR 或状态为 `blocked`/`cancelled` 时不关闭）；本地用 `devflow cleanup` 单独回收工作树和分支，不再改 Issue 状态。
- **禁止**（除非项目负责人在 Issue 中明确批准）：force push（含 `--force-with-lease`）、改写已推送历史
  （rebase/amend 已推送的提交）、直接推送 `main`、`git reset --hard`/`git clean -fdx`/`git checkout -- .`
  丢弃别人的或未保存的成果、`git worktree remove --force`、手工 `git branch -D`（devflow cleanup 在确认
  PR 已合并且本地无多余提交后才会删除）、批量删除分支或工作树。
- `start`、`assign` 成功后运行 `cleanup -auto`，默认只报告。Windows 本机可按 WORKFLOW §6 开启试点。
  每次最多回收一个由新版 start 在默认目录创建的本机任务。须已合入 main 超过 24 小时、Issue 关闭且 done、
  无其他打开的任务 PR、分支尖端等于 PR head、锁与归属匹配、无额外文件（含忽略文件）或进行中的 Git 操作。
  条件不明时保留，结果见主 clone 的 `.devflow/cleanup.log`。不要在工作树中长期保留未保存的编辑。
- 需要 main 的新改动时先 fetch，再把 `origin/main` 合并进任务分支，不要 rebase 已推送的分支。

## 5. 共享契约与协调

下列文件是共享契约。修改前在任务 Issue 里说明要改什么、为什么，等协调者同意（评论里写明），PR 加
`shared-contract` 标签；不要为了完成自己的任务顺手改：

- `core/core.go`（`core.API`）以及各包对外的类型与接口：`core/event`、`core/task`、`core/download`、
  `core/meta/types.go`、`core/install`、`core/java`、`core/launch`、`core/account`、`core/instance`、`core/settings`、`core/netx`、`core/platform`
- `go.mod`、`go.sum`（新增依赖须附 ADR；Core 只能用标准库与 `golang.org/x/*`，`devflow archcheck` 会检查）
- `.github/`（CI、模板、标签）、`tools/devflow/`、`mygo.json`
- `AGENTS.md`、`docs/ARCHITECTURE.md`、`docs/WORKFLOW.md`、`docs/decisions/`

实现某个接口时发现接口不够用：在 Issue 里写出需要的最小改动，由协调者决定是在本任务中改、
还是另开一个小任务先合并（其他依赖它的任务需要同步时尤其如此）。不要擅自改其他模块或整体架构。

## 6. 角色与权限

| 角色 | 谁 | 职责 | 不做 |
|---|---|---|---|
| 项目负责人 | Samuel(作者) | 重大技术决策、接受风险、批准共享契约的大改、最终发布 | — |
| 项目协调者 | Claude Projects 协调会话 | 拆分任务、维护依赖、`devflow ready/assign` 派单、决定集成顺序、在 Issue 留言协调 | 不替开发 Agent 写代码 |
| 开发 Agent | Claude、Codex、Antigravity、MiniMax | 在任务范围内实现、写测试、执行规定测试、如实报告验证级别 | 不改范围外文件、不合并 PR |
| 审核 Agent | 与作者不同的 Agent | 独立检查正确性、安全、兼容性、与架构是否一致，在 PR 中留下审查记录 | 不直接改作者的分支 |
| 集成负责人 | 项目负责人或其授权者 | 确认 CI 通过与审查记录、处理冲突、按顺序 Squash Merge、合并后全局回归 | — |

多个 Agent 共用一个 GitHub 账号时，GitHub 的 “Approve” 不能代表独立审查（GitHub 也不允许作者批准自己的 PR）。
以 PR 中“审查记录”一节为准：写明审核 Agent、检查范围、结论；由项目负责人或集成负责人最终确认合并。
纯文档 PR 可免独立审核。代码、依赖、CI、安全说明及安全相关改动（凭据、令牌、下载校验、进程启动）
须由另一位 Agent 独立审查并留记录。共享契约仍须协调者事先同意，涉及共享契约的非纯文档改动和
#123 至 #127 的每个 PR 都必须有独立审查记录。每次合并须经项目负责人批准。

## 7. 代码规范

- Go 标准风格：`gofmt`、`go vet` 零警告；导出符号写 doc 注释；错误用 `%w` 包装并带上下文；不 `panic` 处理可预期错误。
- **Core 规则**（`core/...`，ADR 0002）：不导入 MyGo 和 `internal/`；无包级可变状态（HTTP 客户端、缓存、路径都注入）；
  平台作为参数（`platform.Platform`），不在逻辑里读 `runtime.GOOS`；长任务走 `task.Handle` 报告进度，
  前端只通过 `event` 得知发生了什么；确定性逻辑写成纯函数。
- 复用审计过的上游代码（复用清单 A/B 类）时：文件头写明来源仓库、文件与行号、提交号、许可证，
  并更新 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。不复制 GPL 等不兼容许可证的代码（只参考行为）。
- 日志与事件不得包含访问令牌、刷新令牌、密码；启动命令记录前先脱敏。
- MyGo 原生 UI：遵守 MyGo 的维护技能（在项目根目录运行
  `go tool mygo skills get maintenance` 读取）与 v1.0.0-beta.15 的文档；只用该版本的 API。
  视图只运行一次，状态放在 signal，后台 goroutine 只能经 `ui.Context.Post` / `mygo.Window.Update` 改 signal；
  `go tool mygo vet ./internal/gui` 必须干净，界面测试用 `ui.NewTester` 且 `tt.Untracked()` 为空。
- 测试：单元测试不访问网络（用 `httptest` 和 `testdata/`）；不靠 `time.Sleep` 等待，等条件或事件；
  需要的 jar/zip 在临时目录生成，不提交二进制；平台相关逻辑用注入的 `Platform` 覆盖所有平台。

## 8. 完成的定义与如实报告

四个验证级别（详见 [docs/TESTING.md](docs/TESTING.md)）：**L0 编译通过 → L1 单元测试通过 → L2 集成测试通过 → L3 实机运行验证通过**。

- PR 和 Issue 中只勾选实际执行过的级别，写明平台与命令；没做的写“未执行”和原因。
- **禁止把未实际验证的功能标为完成。** “应该可以”“理论上支持”不是验证。
- CI 绿只代表 L0/L1/L2 中 CI 覆盖的部分；L3 需要实机证据（日志、截图或命令输出的位置）。

## 9. 安全与合规

- 不提交凭据、API Key、令牌、`.env`、证书私钥；不提交游戏文件、Java 运行时、jar、整合包、安装器、大于 1 MiB 的文件。
  `go run ./tools/devflow check-repo` 在 CI 中检查。
- 不使用真实账户凭据做测试，不做任何付费操作；需要真实账号或 API Key 的验证交给项目负责人。
- 新增第三方依赖或复用第三方源码前确认许可证，记录在 THIRD_PARTY_NOTICES.md。
- 不修改 `research/` 下的审计归档（只读证据）；`research/upstream/` 不进仓库。

## 10. 卡住时

在 Issue 评论写清楚卡在哪里、试过什么、需要谁做什么，把标签改成 `status:blocked`，然后停下或做不受影响的部分。
需要改共享契约、需要别的任务先合并、需要项目负责人决定的事，都走这条路，不要自己绕过。

## 11. 各 Agent 工具的注意事项

- **Claude Code**：`claude -w` / 桌面会话的工作树在仓库内 `.claude/worktrees/<名>`，分支名形如 `worktree-<名>`；
  开始任务时用 `devflow start -adopt` 把它改名为任务分支并登记。会话结束时不要让工具删除仍有未推送成果的工作树。
- **Codex**：应用创建的工作树在 `$CODEX_HOME/worktrees`（默认 `~/.codex/worktrees`），默认是 detached HEAD，
  归档对话或超过数量上限时会被自动删除。**立即** `devflow start -adopt` 建立任务分支并推送；归档对话前确认已推送。
- **Antigravity**：在 IDE 中打开 devflow 创建的任务工作树文件夹（不要打开主 clone）；它会读取本文件（AGENTS.md）。
- **MiniMax**（MiniMax Code `mcode` 等 CLI）：在任务工作树目录中启动；它读取 AGENTS.md。
- 所有工具：设置环境变量 `MINEGO_AGENT=<你的 ID>`；机器 ID 由 `devflow doctor -set-machine mN` 记录在主 clone。
