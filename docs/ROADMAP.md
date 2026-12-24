# MineGo 路线图：首个 Alpha

> 这是计划，不记录实时状态。谁在做、做到哪，看 GitHub Issues 与 Milestone “Alpha”。
> 时间均为新加坡时间（UTC+8）。改动本文件的范围或日期需项目负责人同意。

## 1. Alpha 做什么

**目标：Windows x64 上一个可靠、可用的启动器：原版与四种加载器，加上社区资源的搜索与下载。** 2026-12-13 下午发布
（项目负责人 2026-12-11 决定扩大范围，原定 12-11 发布）。核心功能可靠优先于功能多；不发半成品，来不及就推迟（§5）。

P0（缺一项就不发布）：

- 版本列表（正式版、快照），安装原版，安装时自动准备合适的 Java，用离线账户启动。
- 加载器：Fabric、Quilt、Forge、NeoForge。选择加载器及其版本安装游戏，装好后创建实例。
- 社区资源：Mod、整合包、数据包、资源包、光影，来自 Modrinth 与 CurseForge，经 MCIM 镜像（[ADR 0009](decisions/0009-community-content-via-mcim.md)）。
  按分类、游戏版本、加载器搜索；选择文件下载到实例（数据包选存档，可同时下载必需的依赖）；整合包（.mrpack 与 CurseForge）安装为新实例。
- 下载可靠：大小与哈希校验后才落盘、断点续传、取消后能继续、源卡住会换源或报错、走系统代理。
- 界面：启动、版本与安装（选择加载器）、社区资源、下载（进度、取消）、设置（游戏目录、Java、内存、代理）；下载时界面不卡。
  正版登录只占位：入口可见，说明暂不支持。
- Windows x64 安装包。其余 5 个目标（Windows ARM64、Linux、macOS）只保证能编译（L0），标为实验性。

不在 Alpha：微软登录（等 Azure 应用审批；界面占位）、CurseForge 官方 API（需要 API Key）、Temurin 提供者、macOS/Linux/ARM64 实机验证、自动更新。

## 2. 时间线

| 时间 | 节点 |
|---|---|
| 12/09–12/10 | 第一阶段：原版的 Core 与界面（#1–#11、#15），#12 打包工作流 |
| 12/11 上午 | 项目负责人扩大 Alpha 范围；契约 #49（加载器、社区资源、整合包的 `core.API` 与 fakecore）先审先合；#13、#50、#51 不等契约，并行开工 |
| 12/11–12/12 | #13、#50、#51 合并（契约合并后各自 `git merge origin/main` 接入）；#52、#53 先在 fakecore 上做界面；#54 在 #13、#50、#51 之后 |
| 12/12 晚 | 功能冻结（具体时间由项目负责人定），之后只修缺陷 |
| 12/13 上午 | 实机验收（§4）与打包 |
| 12/13 下午 | 项目负责人决定是否发布 |

## 3. 任务（Milestone “Alpha”，Issue 编号即任务编号）

**关键路径：#49 → #13、#50、#51 → #54 → 实机验收（§4）→ 打包。** 界面 #52、#53 在 fakecore 上与之并行。
第一阶段的关键路径是 #3 → #7 → #15 → #11 → #12。协调者优先保证关键路径上的任务有人做、先审先合。
任务的完整说明（范围、允许修改的文件、验收标准、必须执行的测试）在各自的 Issue 里。

| # | 任务（代码注释中的名称） | 依赖 | 建议 Agent · 机器 | 优先级 | 主要文件 |
|---|---|---|---|---|---|
| 1 | event bus and task manager：事件总线与任务管理器 | — | claude · m1 | P0 | `core/event`、`core/task` |
| 2 | download engine：下载引擎 | — | codex · m2 | P0 | `core/download`、`core/internal/fsutil/hash*.go` |
| 3 | meta: rules, inheritance and repository：规则、继承、版本仓库 | — | minimax · m2 | P0 | `core/meta` |
| 4 | gui: shell and fake core：PCL 风格界面骨架与假 Core | — | antigravity · m1 | P0 | `internal/gui` |
| 5 | java: discovery, selection and Mojang runtime：Java 发现、选择与官方运行时 | — | antigravity · m1（#4 之后） | P0 | `core/java` |
| 6 | launch: command builder：启动命令构建 | #3 | minimax · m2 | P0 | `core/launch/builder*`、`core/launch/testdata` |
| 7 | install: vanilla plan and executor：原版安装管线 | #2、#3 | codex · m2 | P0 | `core/install` |
| 8 | stores: settings, instances and accounts：设置、实例、离线账户的存储 | — | 先空出的 Agent | P0 | `core/settings`、`core/instance`、`core/account` |
| 9 | launch: process runner and logs：游戏进程与日志 | — | claude · m1（#1 之后） | P0 | `core/launch/runner*`、`process*`、`redact*` |
| 10 | core: facade skeleton, CLI and e2e test：门面骨架、命令行工具与端到端测试 | #1 | claude · m1 | P0 | `core/service.go` 等新文件、`cmd/minego-cli` |
| 11 | gui: wire to Core：界面接入真实 Core | #4、#10（实机验收在 #15 之后） | antigravity · m1 | P0 | `internal/gui`、`cmd/minego`、`internal/mygoadapter` |
| 12 | release: Alpha packaging and acceptance：打包与实机验收 | #11、#15 | claude · m1 | P0 | `.github/workflows/release.yml`、`mygo.json`、`docs/` |
| 13 | modloader: Fabric and Quilt：Fabric 与 Quilt 安装与 InstallGame 编排 | #7（契约 #49 合并后接入） | codex · m3 | P0 | `core/modloader/fabric*`、`quilt*` |
| 15 | core: install and launch orchestration：安装与启动编排、命令行实机验收 | #2、#3、#5、#6、#7、#8、#9、#10 | claude · m1 | P0 | `core/` 新文件、`cmd/minego-cli` |
| 49 | contract: loaders, content and modpacks：加载器、社区资源与整合包的 `core.API` 扩展与 fakecore | — | claude · m1 | P0 | `core/core.go`、`core/modloader/modloader.go`、`core/content/content.go`、`internal/gui/fakecore` |
| 50 | modloader: Forge and NeoForge：Forge 与 NeoForge 安装 | —（契约 #49 合并后接入） | codex · m3 | P0 | `core/modloader/forge*`、`neoforge*`、`maven*` |
| 51 | content: search and download via MCIM：社区资源搜索与下载（Modrinth、CurseForge） | —（契约 #49 合并后接入） | claude · m1 | P0 | `core/content` |
| 52 | gui: install with a loader, login placeholder：选择加载器安装游戏、正版登录占位 | #49 | 协调者派单 | P0 | `internal/gui/page_install*`、`page_versions.go` |
| 53 | gui: community content：社区资源搜索与下载页 | #49 | 协调者派单 | P0 | `internal/gui/page_content*` |
| 54 | modpack: install：整合包安装（.mrpack 与 CurseForge） | #13、#50、#51 | 协调者派单 | P0 | `core/modpack`（新建） |

说明：

- 建议分工只是起点，派单以协调者设置的 `agent:*`、`machine:*` 标签为准。需要真实窗口或 Minecraft 的验收（#11、#12，以及 #13、#50–#54 的实机部分）只在 m1。
- #5、#8、#9 不依赖其他任务的实现：它们按已定义的接口编写，测试里用假实现。
- 提前集成，避免最后集中集成：#10 先建立 `core.New`、`minego-cli` 和端到端测试（假 Mojang + 假 Java，CI 中运行）；此后合并的模块在自己的 PR 里接入 `core.New`，并保持端到端测试通过；#15 只做安装与启动编排和实机验收。
- #14 是派单前准备（MyGo beta.8、MIT 许可证、公开前检查），不是业务任务。
- 同时进行的任务文件范围互不重叠，只有 `core/service.go` 例外。#6 与 #9 同在 `core/launch`，#13 与 #50 同在 `core/modloader`，都按文件名前缀分开；
  需要共享的小函数（如 #13、#50 共用的 Maven 解析）由先合并的一方提供。#52 与 #53 都要追加 `gui.go`、`styles.go`、`text.go`：先合并者提供，后者 `git merge origin/main`。
- 契约先行：#49 只定类型、接口、占位方法与 fakecore；#13、#50、#51 先写不依赖契约的部分，#49 合并后 `git merge origin/main` 再实现接口并接入；#52、#53 用 fakecore 开发与测试界面。
- `core/service.go` 的接入顺序：#10 新建它，并接入合并时 main 上已有的模块；比 #10 先合并的模块不碰它。#10 之后合并的模块（#2、#3、#5–#9、#13、#50、#51、#54）在自己的 PR 里只加本模块的接入，按合并先后逐个进入 main：如果该 PR 最近一次 CI 之后 main 上的 `core/service.go` 又变过，先在任务分支上 `git merge origin/main`，CI 重新通过后再合并。#15 最后接入余下的模块。
- 审核者由协调者指定，必须与作者不同（AGENTS.md §6）。

## 4. Alpha 验收矩阵（L3）

在 m1（Windows 11 x64）上，用**干净的游戏目录与数据目录**、离线账户，按 [TESTING.md](TESTING.md) §5 执行，结果写在 #12。
**启动成功 = 进入游戏主菜单并正常退出**；日志出现 `Setting user` 只说明启动开始，不算通过。离线账户只用于合规的本地测试，不连接需要正版验证的服务器。

| 项目 | 内容 | 要求 |
|---|---|---|
| 版本 | 当时的最新正式版（审计时为 26.3）、1.20.1、1.12.2：安装 → 启动并进入主菜单（截图）→ 在主菜单点“退出游戏”：进程退出码 0、日志末尾有 `Stopping!`、没有新的崩溃报告，启动器回到可再次启动的状态 | P0 |
| Java | 三个版本都由 Mojang 官方运行时自动准备（数据目录中没有 Java 时）；手动指定 Java 也能启动 | P0 |
| 取消与续装 | 安装中途取消 → 再次安装：完成，已校验的文件不重复下载 | P0 |
| 网络 | 系统代理下安装成功；源卡住时在设定时间内换源或报错，界面不卡 | P0 |
| 界面 | 下载时界面可操作、进度不倒退；游戏用 javaw 启动，没有控制台窗口 | P0 |
| 其他平台 | 6 个目标交叉编译（CI）；Linux 与 Windows 单元测试（CI） | L0/L1 |
| 认证说明 | README 与发布说明写明：只有离线账户，微软登录暂不支持（界面占位），以及离线账户的限制 | P0 |
| 加载器 | Fabric、Quilt、Forge、NeoForge 各在一个版本上安装 → 启动到主菜单 → 正常退出（版本与细节见 #13、#50） | P0 |
| 社区资源 | Mod、数据包、资源包、光影各搜索并下载到实例一次（Mod 连同必需的依赖，在游戏中加载）；.mrpack 与 CurseForge 整合包各安装并启动一次（细节见 #51、#53、#54） | P0 |

## 5. 集成顺序与降级

- 按依赖顺序合并；同时有多个可合并时关键路径优先。每次合并后 main 的 CI 必须是绿的。
- 共享契约的改动单独成小 PR 先合并，其他任务再 `git merge origin/main`。

来不及时按顺序降级（项目负责人决定）：

1. 不砍功能（项目负责人 2026-12-11：只有微软登录暂缓，界面占位）：加载器与社区资源来不及就推迟发布。
2. Mojang 运行时没通过 L3：Alpha 只用已安装或手动指定的 Java，界面提示如何安装 Java。
3. 1.12.2（旧版 natives）有问题：验收矩阵缩到最新正式版与 1.20.1，发布说明写明。
4. 安装、启动、取消续装中任一项没通过 L3：推迟发布，不发布未验证的功能（AGENTS.md §8）。

## 6. 阻塞项与待决定

| 事项 | 影响 | 需要谁做什么 |
|---|---|---|
| 微软登录 | 正版账户（不在 Alpha，界面占位） | 项目负责人注册 Azure 应用并申请 Minecraft API 权限 |
| BMCLAPI 等镜像 | 已定：游戏本体、依赖库与加载器默认使用 BMCLAPI 并回退官方源（2026-12-10，#40）；社区资源经 MCIM（ADR 0009） | — |
| MCIM 登记 | 已定：项目负责人 2026-12-11 按条款登记启动器名称与 User-Agent `MineGo/<版本>`（ADR 0009） | — |
| 开源许可证 | 已定：自有代码 MIT（2026-12-09，#14） | — |
| 仓库可见性 | 私有仓库 + GitHub Free：没有分支保护，Actions 分钟有限 | 项目负责人倾向公开：#14 完成公开前检查后由项目负责人批准公开，随后启用 main 规则集（WORKFLOW §8） |
| 各机器与 Agent 额度 | 派单 | 在 [MACHINES.md](MACHINES.md) 登记（m3 于 2026-12-11 加入） |

## 7. Alpha 之后（到时再拆成 Issue）

- 微软登录（B9、C4、T07/T08），凭据存 `mygo.Secrets`；Alpha 只有界面占位。
- CurseForge 官方 API（需要 API Key），作为 MCIM 之外的来源（ADR 0009）。
- Temurin 提供者；macOS、Linux、ARM64 实机验证（F01–F03）。
- 自动更新（ADR 0013）、单实例、托盘。
