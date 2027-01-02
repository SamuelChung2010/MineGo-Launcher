# MineGo 整体架构

> 依据：[源码审计报告](../research/report/evaluation-report.md) §10、[复用清单](../research/report/reuse-checklist.md)、
> [交接文档](../research/HANDOFF.md) §3.1 决定 D1–D7，以及 MyGo 的源码与文档（2026-12-08 在本机模块缓存中按 v1.0.0-beta.7 核对，2026-12-09 按 v1.0.0-beta.8 复核）。
> 证据标注沿用审计约定：**[代码]** 读源码确认、**[实测]** 实际运行、**[推断]** 未验证。
> 契约的细节写在各包的 doc 注释里；本文件说明结构、边界和理由。改动本文件需协调者同意（AGENTS.md §5）。

## 1. 目标与约束

| 约束 | 来源 | 对架构的影响 |
|---|---|---|
| MineGo Core 独立于 UI 框架 | D5 | `core/...` 不导入 MyGo，CI 用 `devflow archcheck` 检查 |
| UI 不承担安装、启动等业务 | Phase 0 要求 | GUI 只调用 `core.API`、渲染事件 |
| 后台下载不得阻塞 MyGo 主线程 | D3、D4 | 事件总线后台聚合 + 订阅端 10 Hz 批量投递 + 每批一次 `Post` |
| MyGo 锁定 v1.0.0-beta.15、原生 UI | D1–D3、D7；ADR 0012 | `go.mod` 精确锁定并把 CLI 作为 tool；只用该版本 API |
| 可 Mock、可单元/集成/实机测试 | Phase 0 要求、审计 §10.8 | 依赖全部注入；平台作为参数；纯函数与副作用分离 |
| Windows/macOS/Linux 适配 | 产品定位 | `platform.Platform` 参数化 + `_windows.go` 等构建标签文件 |
| 首发 2026-12-13（2026-12-11 扩大范围后由 12-11 改期，见 ROADMAP） | Phase 0 要求 | 不为未确定的需求建抽象；接口只覆盖 Alpha 需要的边界 |

## 2. 分层

```
┌─────────────── cmd/minego（应用入口：组装 Core、窗口、事件泵）──────────────┐
│ internal/gui（MyGo 原生 UI：视图、Model、Pump）   internal/mygoadapter（netproxy 等）│
└───────────────▲ 事件批次（≤10 次/秒）               │ core.API 调用 ──────────────┘
                │                                     ▼
┌──────────────────────────────── core（门面 core.API）───────────────────────────────┐
│ event（总线、聚合、限频）   task（任务树、状态机、取消）   settings  instance  account   │
├────────────┬──────────────┬─────────────┬──────────────┬────────────────────────────┤
│ install    │ java         │ launch      │ modloader    │ content、modpack*          │
│ 计划→差异→下载→后处理 │ 发现/提供者链/选择 │ 命令构建/进程/日志 │ Fabric/Quilt/Forge/NeoForge │ 经 MCIM 的 Modrinth/CurseForge、整合包 │
├────────────┴──────────────┴─────────────┴──────────────┴────────────────────────────┤
│ meta（清单、版本 JSON、规则、继承、Maven 坐标）   download（下载引擎）   netx（客户端、代理、镜像）│
├─────────────────────────────────────────────────────────────────────────────────────┤
│ platform（OS/架构参数）                     core/internal/fsutil（路径防护、原子写、哈希）  │
└─────────────────────────────────────────────────────────────────────────────────────┘
cmd/minego-cli（无界面命令行，供集成测试与实机验收）      tools/devflow（任务与工作树工具）
                                                   * 尚未创建，由对应任务新增
```

依赖只能自上而下。`core` 门面可以依赖所有 Core 包；Core 包之间的依赖见 §4。

## 3. 目录与模块职责

| 路径 | 职责 | 复用来源（审计编号） | Phase 0 状态 |
|---|---|---|---|
| `core/` | 门面 `core.API`、`Deps`、`Paths`：前端唯一入口 | 新写 | 接口已定义 |
| `core/platform` | 目标平台（Mojang 命名）、类路径分隔符等 | B1 的平台注入 | **已实现+测试** |
| `core/event` | 事件类型、`Bus`/`Subscription` 契约、聚合与限频规则 | C2 | 契约已定义 |
| `core/task` | 任务树、状态机、`Handle`（进度/日志/子任务）、`Manager` | C2 | 契约已定义，`Nop` 已实现 |
| `core/netx` | 可注入 HTTP 客户端、代理模式、镜像接口 | C1、C8 | **客户端与代理已实现+测试** |
| `core/download` | 下载引擎：去重、校验后替换、续传、停滞检测、并发 | B3、C1 | 契约已定义 |
| `core/meta` | 版本数据模型、规则、继承、仓库（清单/已安装/解析） | A1、A2、A5、A13、B1、B2、B13 | **A1 类型已迁移+测试**，其余待任务 |
| `core/install` | 安装：计划→差异→下载→后处理（natives、旧版资源、标记） | A6、B4、B5、C5、C10 | 契约已定义 |
| `core/java` | Java 发现、提供者链（Mojang→Temurin）、选择 | B10、B11、C3 | 契约已定义 |
| `core/launch` | 纯函数命令构建、进程管理、日志流、脱敏 | A3、A4、A16、B14、C6 | 契约已定义 |
| `core/crash` | 崩溃原因分析（纯函数）、日志截取与脱敏；会话记录与导出在 `core/crash_session.go` | 新写 | **已实现+测试**（#165） |
| `core/account` | 微软设备代码登录、Java 版所有权验证、受限离线账户与凭据存储 | A4、B9、C4 | 见 §5.5 |
| `core/instance` | 实例（版本隔离、每实例设置）、launcher_profiles.json 兼容 | A9、C11 | 契约已定义 |
| `core/settings` | 全局设置与存储 | 新写 | 契约已定义 |
| `core/modloader` | 加载器种类与版本、`Provider`（列出版本、产出安装计划） | A10、A11、B6、B7、B8 | 契约已定义（#49）；Fabric/Quilt 由 #13、Forge/NeoForge 由 #50 实现 |
| `core/content` | 社区资源：搜索、分类、文件、依赖，经 MCIM 访问 Modrinth 与 CurseForge（ADR 0009） | C7 | 契约已定义（#49）；客户端、分类表、图标与安装由 #51 实现 |
| `core/modpack` | 整合包（`.mrpack` 与 CurseForge）解析并安装为新实例 | B12 | 由 #54 新建 |
| `core/internal/fsutil` | 路径防护（Within）、原子写、哈希 | A7、A18 | **Within、WriteFileAtomic 已实现+测试**；哈希由下载引擎任务添加 |
| `internal/gui` | MyGo 原生 UI：Model、视图、事件泵；`fakecore` 是带演示数据的 `core.API` 假实现 | 新写 | **骨架+界面测试** |
| `internal/version` | 应用版本号，与 `mygo.json` 的 `version` 一致（测试检查）；传给 `core.Deps.LauncherVersion` | 新写 | **已实现+测试** |
| `internal/mygoadapter` | 用 MyGo 非 UI 模块实现 Core 注入点 | — | netproxy 适配已接入 |
| `cmd/minego` | 桌面应用入口 | — | 可编译、可启动窗口 |
| `tools/devflow` | 任务/工作树工具、仓库检查 | — | **已实现+测试** |

刻意不拆的：`mirror` 并入 `netx`（只是一张 URL 改写表）。`modloader` 与 `content` 由契约任务 #49 先建包（类型与接口），
供并行任务分别实现；`modpack` 由 #54 新建。

## 4. 依赖方向（`go run ./tools/devflow archcheck` 检查前两条）

1. `core/...` 不得依赖 `github.com/egoist/mygo/...`、`internal/...`、`cmd/...`。
2. `core/...` 只用标准库、本模块与 `golang.org/x/...`；其他第三方模块须先写 ADR。
3. Core 内部（由审查把关）：`platform`、`event` 只依赖标准库；`task` → `event`；`netx` 只依赖标准库；
   `download` → `task`、`fsutil`；`meta` → `platform`（远程获取通过注入的 `*http.Client` 与 `netx.Mirror`）；
   `install` → `meta`、`download`、`task`、`platform`、`fsutil`；`java` → `platform`、`task`、`download`；
   `launch` → `meta`、`platform`、`java`、`account`、`event`；`account`、`instance`、`settings` 不依赖下载与安装；
   `modloader` → `download`、`meta`；`content` → `modloader`。
4. `internal/gui` 依赖 `core` 的门面与 `event`/`task` 类型，以及 MyGo；不依赖其余 Core 包的实现细节。

## 5. 关键契约

### 5.1 任务与事件（ADR 0004）

- 长操作（安装、下载 Java、启动）都是任务：`Manager.Start(name, fn)` 立即返回任务 ID；`fn(h Handle)` 在后台运行。
- `Handle` 并发安全：下载引擎可以从多个 goroutine 按文件或按 32 KiB 调用 `Add`，计数是原子的——
  审计中 T11 的数据竞争、T12 的计数倒退在这里从结构上消除。
- 发布事件永不阻塞。订阅端按间隔（默认 100 ms）收到**批次**：同一任务的进度合并为最新值，
  日志按序保留到上限（超出计入 `Dropped`），生命周期事件（开始/完成/失败/取消）不合并、不丢弃，同一任务内有序。
- 取消显式（`Manager.Cancel`），经 `Handle.Context` 传递，必须保留可续装状态（`.incomplete` 标记由 Core 统一管理）。

### 5.2 下载（`core/download`）

一切网络文件经 `Engine.Fetch`。规则写在包注释：同路径只下载一次（修 T10）、唯一临时文件、
校验大小与哈希后原子替换、`Content-Range`/`If-Range` 校验的续传、停滞检测换源（修 T14）、全局与分主机并发、
必需/可选文件区分（修 B4 吞错）、大小+修改时间→哈希缓存（修 T26 的重复哈希）。

### 5.3 安装、Java、启动

- 安装 = 计划（全部文件及大小，总字节数事先可知）→ 差异 → 一次 `Fetch` → 后处理。安装不装 Java（B5）。
  加载器只产出计划，走同一管线（避免 T26 的三次校验）。
- Java = 用户指定 → Mojang 官方运行时 → Temurin → 已发现的 Java；`Supports` 先查可用性，避免 T22 的直接失败。
  Windows 启动用 `javaw.exe`（T25）；探测进程隐藏窗口、设超时、缓存结果（B11）。
- 启动命令构建是纯函数，无文件副作用（B14）；以审计时采集的 7 个版本命令快照（T32）作为金标准测试。
  进程输出逐行作为 `game.log` 事件发布，先脱敏、再识别编码（T27 的乱码）。

### 5.4 门面 `core.API`

GUI 与 CLI 只用 `core.API`：订阅事件、查询任务、取消、列版本、开始安装/启动、实例、Java 列表、设置。
开始工作的方法返回任务 ID 不阻塞。GUI 测试使用实现同一接口的假实现，所以 GUI 与 Core 可以并行开发。

#49 为 Alpha 增加的方法（加载器版本与安装、存档列表、社区资源的搜索/分类/文件/图片/安装、整合包安装）在对应任务接入前
返回 `core.ErrNotImplemented`，开始工作的方法则让任务以 `core.not-implemented` 失败；界面任务（#52、#53）先用
`internal/gui/fakecore` 的演示数据开发。图片同样经 Core 获取并缓存在 `Paths.Cache`，前端不直接联网。

### 5.5 账户与启动验证（`core/account`）

- `core.Deps` 注入应用的公开 Client ID 和 `SecretStore`。GUI 使用 `LoginMicrosoft` 发起可取消任务，用户代码只交给对话框回调。微软 OAuth 设备代码流程请求 `XboxLive.signin offline_access`，依次进行 Xbox Live、XSTS 和 Minecraft 服务认证，不经下载镜像。
- `account.Manager` 仅在 Java 版权益和游戏档案都有效后保存会话。MyGo 适配器将会话分段存入系统凭据库，最后写入分段索引。macOS 上每个会话或绑定写成一条记录，旧的分段格式照常读取，下次写入时换成一条（[ADR 0015](decisions/0015-macos-one-keychain-item.md)）。登录的到期时间与公开资料不同时不使用它。`accounts.json` 只含公开资料，修改文件无法设置有效的 `Verified`。设置只记录所选账户 ID 和离线名，不含令牌。
- `Accounts` 列出本机身份，`RemoveAccount` 删除凭据和本地档案。GUI 与 CLI 共用 `Launch`，在准备游戏前和创建命令前检查身份。微软访问令牌即将过期时通过刷新令牌重新认证、检查权益与档案。
- GUI 通过 `BindOffline` 显式指定已验证的微软档案。公开记录保存所属 ID 与显示名，系统凭据库按应用 ID 与离线 UUID 单独保存所属 ID。移除微软档案或刷新被明确拒绝时保留绑定，原账户重新验证后可恢复。
- 离线启动时，`Manager.Player` 从玩家名重算离线 UUID，核对公开记录与受保护绑定，再检查所属档案及其受保护会话。此路径不调用微软服务，也不把令牌交给离线玩家。旧设置和 CLI 的 `--name` 只选择身份，不能创建绑定。
- 访问令牌只传给实际游戏进程，命令记录和游戏输出先脱敏。登录错误按 HTTP 状态、OAuth 错误和 XErr 分类，任务事件不转发服务器响应正文。

## 6. 线程模型与 MyGo 集成

已核对的 MyGo 事实（beta.7 核对，beta.8 复核，引用的行号不变）：

- 视图只运行一次；状态在 signal；signal 归主线程。后台 goroutine 改 signal 必须通过
  `ui.Current()` 取得的 `Context.Post(fn)` 或窗口外的 `mygo.Window.Update(fn)` **[代码]** `docs/ui/views.md`「Change the state from other goroutines」。
- `Post` “runs fn on the main thread soon … safe from any goroutine”，不等待 **[代码]** `ui/engine.go:1399-1401`；
  `Window.Update` “returns without waiting for fn”，且一次调用内对 signal 的写入合并为一次唤醒 **[代码]** `content.go:175-204`。
- 测试：`ui.NewTester` 无窗口运行视图，可点击、输入、读文本，`Untracked()` 报告绑定外读取 **[代码]** `docs/ui/testing.md`；
  `mygo vet` 检查原生 UI 的常见错误 **[代码]** `docs/cli.md`。本仓库的界面测试已在 Windows 上通过 **[实测]**。

因此 MineGo 的做法：`internal/gui.Pump` 在独立 goroutine 中读取订阅批次，每批调用一次 `post`（`Window.Update`），
在主线程用 `Model.Apply` 折叠进 signal。主线程的负担由订阅间隔决定（约 10 次/秒），与下载并发度无关；
`Post` 不阻塞，所以界面卡顿也不会反压 Core。

## 7. MyGo 自带模块评估（D5 要求）

| 模块 | 是什么（已核对） | 结论 |
|---|---|---|
| `transfer` | 剪贴板与拖放的数据模型（`transfer/data.go:1-3`、`docs/data-transfer.md`），**不是下载引擎** | 不用于下载；下载引擎在 `core/download` 自研（审计 C1 的结构性问题本来也要求重写） |
| `netproxy` | 按系统设置解析代理：先环境变量，再 WinHTTP/CFNetwork/GIO（含 PAC、WPAD），结果缓存 5 秒（`netproxy/netproxy.go:1-35`）；只依赖标准库与 purego | **采用**：通过 `internal/mygoadapter.SystemProxy` 注入 `core.Deps.Proxy`，Core 不导入 MyGo；直接修复 T09“不走代理” |
| `mygo.Secrets` | 系统凭据库读写（`secrets.go`） | 已接入 `account.SecretStore`，GUI 和 CLI 共用同一服务名 |
| 自动更新 | `updater.go`：检查 GitHub 最新 Release，验证签名后替换应用，新版本在打开窗口前崩溃时退回 | **采用**（ADR 0013）：在 `cmd/minego/updater.go` 接入，界面在 `internal/gui/update.go`，Core 不参与 |
| 单实例、托盘、安装包 | `single_instance.go`、`mygo build` | 用 `mygo build` 出安装包；其余按需接入 |

## 8. 平台抽象

- Core 的规则、natives、Java 选择都接收 `platform.Platform`，所以 x64 的 CI 可以为 ARM64 与 macOS 写单元测试。
- 必须调用系统的代码（注册表、隐藏窗口、凭据库）放在 `xxx_windows.go`/`xxx_darwin.go`/`xxx_linux.go`，
  对外只暴露平台无关的函数；其他平台提供返回 `errors.ErrUnsupported` 的实现，保证 6 个桌面目标都能编译（CI 交叉编译）。
- 发布构建 `CGO_ENABLED=0`（MyGo 无 cgo）；Windows 原生 UI 应用可用 `GOFLAGS=-tags=mygo_nowebview` 去掉 WebView2，
  减少杀毒软件误报 **[代码]** MyGo `docs/cli.md` 环境变量表；由发布任务验证。

## 9. 测试架构

见 [TESTING.md](TESTING.md)。要点：单元测试用 `httptest` 本地服务器与 `testdata/`，不访问网络；审计中的白盒故障
（卡死、同路径并发、取消、代理、校验失败）改写为回归测试；启动命令以 `research/verify/results/cmd-go-*.json` 为金标准；
实机验收用无界面 CLI（`cmd/minego-cli`，由门面任务创建）在真实网络与真实 Java 下安装并启动。

## 10. 第三方代码

- 方案 C：从 `syaniclauncher/minecraft-lib-golang`（BSD-2-Clause，提交 `bcfeaa3`）按复用清单摘取 A/B 类代码，
  重组到上表的包中；不整体依赖、不 Fork。Python 上游（BSD-2-Clause，`2eec8cd`）的测试数据翻译为一致性测试。
- 每个迁移文件的文件头写明来源文件、行号、提交与许可证；汇总在 [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md)。
- GPL 等许可证的启动器（HMCL、PCL 等）只参考行为，不复制代码。

## 11. 不做的事

- 不拆多 Go module（单 module + 导入规则检查已足够，多 module 会给多 Agent 带来版本与 `replace` 负担，见 ADR 0002）。
- 不为 Alpha 之外的功能预建接口（第三方验证、崩溃分析等到对应任务再定）。
- 不建依赖注入框架、插件系统或通用工作流引擎。
