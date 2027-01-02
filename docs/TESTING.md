# 测试与质量门槛

## 1. 四个验证级别

| 级别 | 含义 | 怎么证明 | 谁/哪里 |
|---|---|---|---|
| **L0 编译通过** | 6 个桌面目标都能编译（windows/linux/darwin × amd64/arm64，`CGO_ENABLED=0`） | CI `Cross-build` | CI |
| **L1 单元测试通过** | 包内逻辑在注入的假依赖下正确；不联网、不启动游戏 | `go test -race ./...`（CI：Linux + Windows） | 本机 + CI |
| **L2 集成测试通过** | 多个 Core 包一起工作：本地 `httptest` 服务器模拟 Mojang/镜像/Adoptium，真实文件系统，真实子进程（如假的 Java 程序） | `go test -race ./...` 中带 `Integration` 前缀的测试；需要外网的用 `MINEGO_ONLINE=1` 开启 | 本机 + CI（离线部分） |
| **L3 实机运行验证通过** | 真实网络、真实 Java、真实 Minecraft：安装并启动到**游戏主菜单**（截图为证），再从主菜单正常退出（退出码 0、日志有 `Stopping!`、没有新的崩溃报告）；只出现 `Setting user` 不算通过；GUI 在真实窗口中可用 | 按 §5 的验收步骤，在 Issue/PR 中附日志或截图位置 | 指定开发机（MACHINES.md） |

规则：

- PR 与 Issue 中**只勾选实际执行过的级别**，写明平台与命令；没执行的写“未执行”及原因。CI 绿 ≠ L3。
- 功能“完成”至少需要任务验收标准中列出的级别。Alpha 的 P0 功能都要求 Windows x64 的 L3（ROADMAP §4）。
- 发现缺陷时记录是在哪一级发现的（缺陷模板），用于改进前面的测试。

## 2. CI 门槛（`.github/workflows/ci.yml`）

每个非草稿 PR 与每次推送 main：

| 作业 | 内容 |
|---|---|
| Checks | 工具链与 go.mod 一致；`gofmt`；`go mod tidy -diff`；windows/linux/darwin 三平台 `go vet`；`go tool mygo vet ./internal/gui`；`devflow archcheck`（Core 导入规则）；`devflow check-repo`（凭据、>1 MiB 文件、jar/exe/zip 等禁止文件）；govulncheck |
| Test (Linux)、Test (Windows) | `go build ./...`；`go test -race -count=1 ./...`（含 MyGo 原生 UI 的 `ui.NewTester` 测试） |
| Cross-build | 一个作业依次为 6 个目标编译全部包与 `cmd/minego`，两步都用 `-trimpath`，后一步复用前一步的编译结果 |
| Test (macOS) | 仅手动触发 |
| Task record | PR 来自 `task/NNN-slug`、正文 `Refs #NNN`、填写 Agent 与 Machine、不用关闭关键字 |

只改文档的 PR 不编译、不跑测试，只做 `devflow check-repo` 和 Task record。各作业照常启动并显示通过，
但这时的通过不代表编译或测试通过。

- 算只改文档：改动的文件全部是根目录的 `README.md` 或在 `docs/` 下，且没有 `.go` 文件。
- 不算：改了其他任何文件，包括 `CHANGELOG.md`（有测试读取它）。把代码文件移进 `docs/` 也不算。
- 判断不出来时跑完整 CI。推送 main 总是跑完整 CI。

本地提交前至少运行：`gofmt -l .`、`go vet ./...`、`go test -race ./...`（改了 GUI 再加 `go tool mygo vet ./internal/gui`）。
Windows 上 `-race` 需要 cgo 与 gcc（m1 使用 MSYS2 ucrt64 的 gcc）。

## 3. 测试约定

- 单元测试不访问网络：用 `httptest.Server` 模拟服务，数据放在包内 `testdata/`（`.gitattributes` 保证字节不被改动）。
- 不用 `time.Sleep` 等待：等通道、条件或事件；超时只用来把挂起变成失败。MyGo 界面测试用 `Tester.Advance` 推进虚拟时钟。
- 平台相关逻辑用注入的 `platform.Platform` 为 Windows/macOS/Linux × x64/ARM64 各写用例，不依赖运行测试的机器。
- jar、zip、natives 等在测试里于临时目录生成；仓库不放二进制。
- 并发代码必须有 `-race` 下的并发测试；审计中的故障场景要变成回归测试：
  T10（同一文件被多个库并发下载）、T11/T12（进度计数竞争与回调乱序）、T13（取消与续装）、T14（下载卡死）、
  T15（`.incomplete` 标记）、T09（代理）、T16（相对路径的游戏目录）、T07（微软登录错误分类，登录任务开始时）。
  参考实现在 `research/verify/_whitebox/`。
- 启动命令金标准：`research/verify/results/cmd-go-*.json`（7 个版本，T32 已与 Python 上游逐项一致）。命令构建任务把它们
  规范化（路径替换为占位符）后放入 `core/launch/testdata/`，逐项比较（#6 已完成）。与快照只有两处不同：MineGo 总是传入
  版本的日志配置参数（旧版的 Log4Shell 修复在其中），位置与上游开启 `enableLoggingConfig` 时相同，即主类之前；
  classpath 中重复的条目只保留第一次出现的（快照里 1.12.2 原版和 Forge 的 text2speech 各出现两次）。
  `TestGoldensTraceToResearch` 检查金标准就是快照加上这两处改动。
- Python 上游（BSD-2）的 143 个测试与 `tests/data` 可翻译为规则、继承、natives、mrpack 的一致性测试；翻译时注明来源。

## 4. MyGo 原生 UI 测试

- 每个页面有 `ui.NewTester` 测试：点击、输入、断言文本，结尾检查 `tt.Untracked()` 为空。
- 页面依赖 `core.API` 的假实现，模拟进度、失败、取消，不启动真实 Core。
- `go tool mygo vet ./internal/gui` 在 CI 中运行，必须干净。
- 真实窗口（L3）：在 m1（Windows x64）上 `go tool mygo dev` 或安装包运行，检查布局、高 DPI、深浅色、下载中界面不卡顿。

## 5. 实机验收（L3）步骤

在指定机器的**干净游戏目录**中验证。不要使用个人的 `.minecraft`。先按以下步骤核对账户行为。

- 默认构建使用空账户库，确认首页禁用离线选项并显示登录提示，CLI 的 `launch 26.4 --name Steve` 被 Core 拒绝。绑定玩家名到 A，再登录 B。移除 A 后确认原离线名锁定并提示重新登录 A，CLI 同样拒绝。移除 B 后重复空账户检查。
- 项目负责人使用本项目的 Client ID 在微软官方页面完成授权。获批前检查 `login_with_xbox` 的 403 提示，获批后验证正版进入游戏、续期、显式绑定旧离线名和离线启动。保存截图前关闭设备代码对话框。检查设置、日志、事件和命令记录，不得包含设备代码或令牌。
- 仅在 `_test.go` 使用模拟认证和内存凭据库构造已验证账户。所有发布和开发构建均执行相同的正版验证。

游戏启动验收步骤如下。

1. 安装并启动 Alpha 验收矩阵中的每个版本（ROADMAP §4），每个版本：安装耗时、文件数、字节数、进入主菜单的截图；在主菜单点“退出游戏”后的退出码、日志末尾（含 `Stopping!`）、`crash-reports/` 中有无新文件。
2. 安装中途取消，再继续，确认完成且未重复下载已校验文件。
3. 断网/卡住的源：确认停滞检测在设定时间内换源或报错，界面不卡死。
4. 系统代理开启时（m1 本机使用本地代理）安装成功。
5. 结果写在验收 Issue 的评论中，附日志文件位置（不提交到仓库，除非是脱敏后的小文本证据）。

## 6. 依赖与敏感信息检查

- `govulncheck`（CI）：只报告代码实际可达的漏洞；工具链自身的漏洞通过升级 `go.mod` 的 `toolchain` 修复（共享契约，需协调者同意）。
- `devflow check-repo`（CI、提交前）：凭据模式（GitHub/AWS/Anthropic/OpenAI 密钥、JWT、私钥、CurseForge 密钥、微软刷新令牌、
  赋值形式的 secret/password）、大于 1 MiB 的文件、jar/exe/dll/zip/mrpack/pfx 等禁止类型、`.env`。测试中的假凭据在同一行写
  `devflow:allow-secret`。
- 新增依赖：在 PR 中列出模块、版本、许可证，更新 THIRD_PARTY_NOTICES.md；Core 只能用标准库与 `golang.org/x/*`（archcheck）。

## 7. Core 门面与端到端测试

`core.New(deps)`（`core/service.go`）是所有前端（GUI、`cmd/minego-cli`、测试）构造 Core 的唯一入口。#10 接入了当时
main 上的模块：事件总线与任务管理器（共用一个 Clock）、下载引擎（`Retries` 为 2；哈希缓存在
`Paths.Cache/download-hashes.json`，重启后不重复计算哈希）。#26 接入了 #3 的版本仓库：`Versions` 用同一个 HTTP
客户端取 Mojang 的版本清单，缓存在 `Paths.Cache/meta/` 下，一小时内重启不再请求。版本仓库还没有游戏目录，#8 接入设置时
让它使用设置中的 `GameRoot`；在那之前已安装列表为空。#6 在 `service` 中加了启动命令构建器（`launch.NewBuilder()`，
纯函数，不读写文件），`Launch` 还要等 #9 的运行器和 #15 的编排。还没接入的方法返回包装 `core.ErrNotImplemented` 的错误
（用 `errors.Is` 判断），消息写明在等哪个任务；`Install`、`Launch` 返回的任务以错误码 `core.not-implemented` 失败。

**模块任务如何接入**（顺序见 ROADMAP §3，一次一个模块）：

1. `core/service.go` 自上次 CI 后有变化（别的模块先合并了）时，先 `git merge origin/main`。
2. 在 `service` 中加本模块的字段，在 `newService` 中构造；依赖从 `Deps` 和已有字段取（HTTP 客户端、`downloads`、
   `tasks`、平台、路径），不新建第二个下载引擎或任务管理器。只改本模块的方法，删掉它们的 `notImplemented(...)`。
3. `core/service_test.go` 的 `TestUnwiredMethodsReturnNotImplemented`、`TestInstallAndLaunchFailAsNotImplemented`
   中去掉已接入的方法。
4. 端到端测试中对应的步骤会自动运行（不再跳过），让它通过。需要假 Mojang 提供更多内容时改
   `core/fakeworld_test.go`，需要假 Java 有新行为时改 `core/testdata/fakejava`。
5. `cmd/minego-cli` 的 `TestUnwiredCommandsFail` 逐条列出还没接入的命令及其等待的任务，接入后这些命令不再那样失败，
   测试会报错：从列表中删掉本模块的命令（`--root`、`--name` 属于 #8）。命令输出要变时在本任务中改 CLI 及其测试。

**端到端测试** `TestIntegrationEndToEnd`（`core/e2e_test.go`，L2，不联网）按顺序运行下列步骤。方法未接入时步骤用
`t.Skip` 写明在等哪个任务；依赖的步骤没通过时也跳过。

| 步骤 | 检查什么 | 何时运行 |
|---|---|---|
| download | 下载引擎在任务中从假 Mojang 取一个版本的全部文件：一次 503 被重试，进度合计正确，重启 Core 后不再请求 | 现在（#1、#2） |
| settings | 保存游戏目录、离线名、Java 路径，新建的 Core 能读回 | #8 |
| versions | 最新版本与可安装列表来自假 Mojang 的清单；清单经注入的客户端只请求一次，重启 Core 后不再请求 | 现在（#3、#26） |
| java | 从 `JAVA_HOME` 找到假 Java 21.0.8 | #5 |
| install | 文件齐全且 SHA-1 正确，版本列表显示已安装；再装一次不下载任何文件 | #7、#15（settings 通过后） |
| launch | 用离线名启动假 Java：运行的是该版本的 `mainClass`，classpath 含该版本的客户端 jar；本次游戏会话的日志含 `Setting user`、`Stopping!`，并以正常退出的 `game.exited` 结束 | #6、#9、#15（install 通过后） |

- **假 Mojang**（`core/fakeworld_test.go`）：一个 `httptest` 服务器回答所有主机（piston-meta、piston-data、
  libraries、resources），Core 拿到的 HTTP 客户端把请求转给它，所以元数据里仍是官方 URL。两个版本（release、
  snapshot）的版本 JSON、库、每个系统一个 natives 库、资源索引与对象、日志配置、客户端 jar 都在测试时生成于临时目录。
  `failNext` 注入 503，`requestsFor` 统计请求次数。
- **假 Java**（`core/testdata/fakejava`）：测试时用 `go build` 编译进临时 JDK 目录（`bin/java`，Windows 另有
  `javaw.exe`，`release` 文件给出版本和厂商）。回答 `-version`、`-XshowSettings:properties -version`、`--version`；
  作为游戏启动时像 java 一样在 classpath（没有 `-cp` 时为工作目录）的 jar 或目录里找主类的 `.class` 文件。找不到主类，
  或 classpath 中有不存在、既不是 jar 也不是目录的条目时（java 会跳过这种条目，这里从严，以便发现没下载到的库），打印
  `Error: Could not find or load main class <主类>` 并以 1 退出；否则把这次启动记入工作目录的 `fakejava-run.json`
  （全部参数 `args`、主类 `mainClass`、classpath 各条目 `classPath`），打印 `Setting user: <名字>` 和 `Stopping!` 后以 0 退出。
  假 Java 只能确认主类找得到：用依赖库里的类当主类、classpath 里没有客户端 jar，它也会照常运行，所以 launch 步骤用
  `checkGameRun` 核对记录（`TestCheckGameRun` 用这两种反例检查它）。`TestIntegrationFakeJava`、`TestIntegrationFakeMojang`
  检查这两个替身本身。
- **游戏退出**：`game.exited` 的 `Message` 写游戏进程的退出状态，其中退出码写作 `exit status <码>`（Go 的
  `os.ProcessState.String()`，如 `exit status 1`）或 `exit <码>`（如 GUI 假 Core 的 `正常退出 (exit 0)`）；被信号结束时
  写信号（`signal: killed`），没有退出码。只有退出码为 0 且没有 `Err` 才算正常退出，非零退出码、没有退出码、带 `Err`
  都算失败。端到端测试的 launch 步骤和 `minego-cli launch` 用同一条规则：前者要求正常退出，后者遇到失败以 1 退出。
  #9 的运行器发布 `game.exited` 时按此填写。
- **minego-cli**：`go run ./cmd/minego-cli [--data 目录] [--cache 目录] [--root 游戏目录] <命令>`，命令为
  `versions`、`java`、`install <版本>`、`launch <实例> [--name 离线名]`。结果输出到 stdout，进度与日志输出到 stderr；
  退出码 0 成功、1 失败或取消（`launch` 还要求游戏正常退出）、2 用法错误；Ctrl+C 取消任务，再按一次立即退出。
  Core 从设置读取游戏目录和所选账户。`--root`、`--name` 会写入设置，指定 `--name` 时只选择已绑定的离线身份，由 Core 校验其所属账户。默认数据目录为 `os.UserConfigDir()/MineGo`，缓存目录为 `os.UserCacheDir()/MineGo`。
