# 0013 自动更新用 MyGo 自带的更新器，更新包签名，从 GitHub 最新 Release 获取

- 状态：提议（合并前需要项目负责人创建签名密钥，见“需要项目负责人做的事”）
- 日期：2026-12-24
- 决定者：项目负责人批准做自动更新（任务 #120）；方案细节待审查
- 依赖：[0012](0012-upgrade-mygo-beta15.md)（MyGo beta.15）

## 背景

v0.3.0 及更早的版本只能到 GitHub 发布页手动下载。MyGo 已经带有更新器（`mygo.Updater`）和现成的更新窗口
（`plugins/updater`），`mygo build` 会生成签名的更新包。所以不自己写下载、校验和替换。

## 决定

- **接入**：`cmd/minego/updater.go` 使用 `plugins/updater`，窗口固定用简体中文。启动约 10 秒后检查一次，之后每天一次；
  “更多”页有“检查更新”按钮。默认先询问再安装，用户可以在窗口里勾选“以后自动下载并安装更新”，也可以跳过某个版本。Core 不参与。
- **来源**：GitHub 上标为 Latest 的 Release，也就是最新的正式版。预发布版不会推送给用户。
- **真实性**：每个更新包和差分包用 Ed25519 私钥签名，签名内容包含应用标识、平台、版本和 SHA-256。应用只安装能用内置公钥验证的包，
  所以被篡改的包，或者拿旧版本、别的平台的包来冒充，都会被拒绝。下载只走 HTTPS。
- **网络**：和下载一样使用设置中的代理，默认跟随系统。改动后重启 MineGo 生效。
- **失败**：后台检查失败时不打扰用户，过后再试；手动检查或安装失败时显示中文说明，当前版本不变。
  新版本第一次启动时还没显示窗口就退出，下一次启动会自动换回旧版本并说明情况，之后不再提示那个版本。
- **游戏或下载正在进行时**：安装更新不影响正在运行的 MineGo 和游戏，新版本下次打开时生效。选择“立即重新启动”等同于关闭窗口再打开：
  下载会取消（可以续装），游戏继续运行。Windows 上新版本马上打开；macOS 要等游戏退出、旧进程结束后才替换并打开。
- **更新说明**：更新窗口显示 `CHANGELOG.md` 中对应版本的一节，每次发版都要写。

## 发布流程的变化

1. `release.yml`（Windows）和 `release/build-macos.sh`（macOS）都需要签名私钥，缺少私钥或 `mygo.json` 中没有 `updates` 时直接失败。
2. 除安装包和校验文件外，还要把两边的 `minego-launcher-<版本>-<平台>.tar.gz`、`update-<平台>.json` 和 `*.delta`（有的话）
   上传到同一个草稿 Release，标签为 `v<版本>`。文件齐了再发布，并标为 Latest。
3. 缺少某个平台的 `update-<平台>.json` 时，那个平台的用户检查不到更新，直到下一个完整的 Release。

## v0.3.0 的用户

v0.3.0 没有更新器，也没有办法远程推送。用户需要最后手动安装一次带更新器的版本，账户和设置会保留。
那次的发布说明要写明这一点，README 已写。

## 需要项目负责人做的事

私钥只由项目负责人创建和保管，不进仓库、Issue、PR 或聊天。**丢了私钥，已安装的版本就再也收不到更新；泄露了私钥，别人就能签出假更新。**

1. 在 Mac mini 的仓库目录运行 `go tool mygo keygen`。私钥写到 `~/Library/Application Support/mygo/update-keys/mygo-update.key`，
   `build-macos.sh` 会从这里读取。另外在密码管理器里存一份备份。
2. 在 GitHub 仓库的 Settings → Environments 新建 `release`，Deployment branches 只允许 `main`，
   再把私钥内容存为这个环境的 secret `MYGO_UPDATER_PRIVATE_KEY`。不要存成仓库级 secret，否则任何能推分支的 Agent 都能改工作流读到它。
3. 把公钥 `mygo-update.pub` 的内容（可以公开）写进 `mygo.json`：

   ```json
   "updates": {
     "publicKey": "<mygo-update.pub 的内容>",
     "github": "SamuelChung2010/MineGo-Launcher"
   }
   ```

## 放弃的方案

- 只提示有新版本、打开发布页：每次仍要手动下载安装，macOS 每次都要重新放行。
- 自己写更新界面，嵌进主窗口：外观更统一，但要自己维护下载、取消、重启等状态，目前不值得。以后可以换掉，签名和发布流程不受影响。
- 只用 SHA256SUMS 校验：校验文件和安装包在同一个地方，能替换安装包的人也能替换它。

## 影响

- 更新器的状态保存在用户配置目录的 `MineGo Launcher/updater.json`，与 MineGo 自己的数据目录 `MineGo` 分开。
- macOS 版只有 ad hoc 签名，每个版本的签名都不同。更新后第一次读取账户时，钥匙串可能要求输入密码授权，需要在 m2 上确认。
- 实机测试不需要发布 Release：用 `e2e` 标签构建，并让 `MINEGO_UPDATE_DIR` 指向 `mygo build` 的输出目录，就会从本地读取更新，签名照常校验。

## 回滚

revert 任务 #120 的 squash 提交，新版本就不再带更新器。已经装了更新器的用户仍会检查 GitHub 的最新 Release；
只要那个 Release 没有 `update-<平台>.json`，他们就不会收到更新。
