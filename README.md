# MineGo Launcher

> MineGo Launcher 不是 Minecraft 官方产品，未经 Mojang 或 Microsoft 批准，也与其无关。
> NOT AN OFFICIAL MINECRAFT PRODUCT. NOT APPROVED BY OR ASSOCIATED WITH MOJANG OR MICROSOFT.

轻量、跨平台、开源的 Minecraft Java 版启动器，体验向 PCL 看齐。Go + [MyGo](https://github.com/egoist/mygo)
v1.0.0-beta.15 原生 UI，Core（`core/...`）独立于界面框架。

**当前源码版本：v0.5.0**（说明见 [docs/releases/v0.5.0.md](docs/releases/v0.5.0.md)）。可下载的安装包（Windows x64、macOS Apple Silicon）以 [GitHub Releases](https://github.com/SamuelChung2010/MineGo-Launcher/releases) 上标为 Latest 的版本为准。早先的 v0.1.0-alpha.1 因离线账户无需验证正版，安装包已于 2026-12-16 撤下（见 [#91](https://github.com/SamuelChung2010/MineGo-Launcher/issues/91)）。

An independent, free and open-source launcher for Minecraft: Java Edition. English description of the Microsoft sign-in and ownership verification: [see below](#microsoft-sign-in-and-ownership-verification-english).

## 账户与正版验证

MineGo 使用自己的微软应用 ID，已获得 Minecraft API 授权。进入游戏前需要用拥有 Minecraft: Java Edition 的微软账户登录。

1. 在首页选择“正版”并点击“微软登录”。MineGo 使用微软官方 OAuth 设备代码流程。请只在微软官方页面输入设备代码并登录。MineGo 不会看到或保存你的密码。
2. 授权后，MineGo 依次通过 Xbox Live 和 XSTS 认证，向 Minecraft 服务换取访问令牌，再检查账户是否拥有 Minecraft: Java Edition 并读取游戏档案。两项都通过后才标记为已验证。
3. 微软刷新令牌和 Minecraft 访问令牌只保存在本机系统凭据库中。使用微软账户启动时，MineGo 会在令牌即将过期时自动续期并重新验证。

每个离线玩家名都需要绑定到一个已验证的微软账户。首次使用或升级后，请登录拥有游戏的微软账户，打开「离线」，输入或选择玩家名，确认所属账户后点击「绑定」。只有一个已验证账户时会自动选中它。旧版保存的名字在绑定前不能启动。命令行 `--name` 只能选择已经绑定的名字。要解除绑定，请先登录原所属微软账户，在「离线」中选择玩家名并点击「移除」，随后即可重新绑定。

离线身份验证只检查本机凭据，不联网刷新令牌。移除所属账户，或本机确认验证失效（续期时确认账户不再拥有游戏或刷新令牌已被撤销）后，该玩家名会锁定，重新登录原账户才能恢复。其他已验证账户无法解锁或接管它。离线账户无法加入要求正版验证的服务器或 Realms。

**皮肤与披风**。在「正版」选择「皮肤」，可上传经典或纤细模型的 PNG（64×64 或 64×32，最大 1 MiB）、恢复默认皮肤、选择或隐藏已拥有的披风。更改只通过 Minecraft Services 官方接口提交。头像只从 `https://textures.minecraft.net/` 加载，读取失败时显示默认头像。离线玩家名始终显示默认头像。

MineGo 不支持 authlib-injector 或其他第三方认证服务，不提供或启用第三方披风，也不分发游戏文件。

## Microsoft sign-in and ownership verification (English)

MineGo Launcher is an independent, free and open-source (MIT) launcher for Minecraft: Java Edition. It is not an official Minecraft product and is not approved by or associated with Mojang or Microsoft. This section describes how the launcher authenticates players, for reviewers and users who do not read Chinese. The implementation is in [`core/account/microsoft.go`](core/account/microsoft.go), [`core/account/manager.go`](core/account/manager.go) and [`core/account/offline.go`](core/account/offline.go).

**Status:** MineGo's application ID is approved for the Minecraft Services API. The flow below has shipped since v0.2.0-beta.1. The source tree is at v0.5.0 ([release notes](docs/releases/v0.5.0.md)); downloadable installers are the Latest release on [GitHub Releases](https://github.com/SamuelChung2010/MineGo-Launcher/releases).

**Application identity.** MineGo uses its own Azure application (public client ID `92b5e2aa-887e-480f-9f4c-d519d1f518ae`, defined in [`internal/version/version.go`](internal/version/version.go)). It does not use borrowed application IDs, authlib-injector, or any third-party authentication service.

**Sign-in flow.**

1. The user clicks "Microsoft sign-in". MineGo starts the OAuth 2.0 device code flow at `https://login.microsoftonline.com/consumers/oauth2/v2.0/` with scope `XboxLive.signin offline_access`, and shows the code together with the official Microsoft verification page (`https://www.microsoft.com/link`). The user signs in on Microsoft's own page in their browser. MineGo never sees, asks for or stores the password.
2. MineGo exchanges the Microsoft token for an Xbox Live token (`user.auth.xboxlive.com`), then an XSTS token for `rp://api.minecraftservices.com/` (`xsts.auth.xboxlive.com`), then a Minecraft access token (`api.minecraftservices.com/authentication/login_with_xbox`).
3. It checks ownership of Minecraft: Java Edition (`/entitlements/mcstore`) and reads the player profile (`/minecraft/profile`). The account is marked as verified only if both succeed. Clear errors are shown for an unapproved application, missing ownership, a missing profile, Xbox account problems and an expired refresh token.
4. The Microsoft refresh token and the Minecraft access token are stored only in the operating system's credential store (Windows Credential Manager, macOS Keychain, or Linux Secret Service via libsecret). They are never written to settings files, logs or events, and they are redacted from the recorded launch command. Tokens are refreshed and ownership is re-checked when a Microsoft account launches with an expiring token. If the refresh shows that the account no longer owns the game, has no profile, or the refresh token was revoked, the stored session is deleted, which also locks the offline names bound to it.

**Skins and capes.** Verified players can upload a classic or slim PNG (64×64 or 64×32, up to 1 MiB), reset their skin, or select or hide an owned cape. Changes go exclusively through Minecraft Services. Avatars use only official textures from `https://textures.minecraft.net/`. Offline profiles and failed loads show the default avatar.

**Offline profiles.** Gameplay requires verified ownership. An offline player name can only be created by binding it to a specific Microsoft account that has passed the ownership check above. Offline launches check the bound account's stored session locally without contacting Microsoft. Removing that account, or clearing its local session (which also happens when a refresh confirms the account no longer owns the game or the refresh token was revoked), locks every offline name bound to it; another account cannot unlock or take it over. MineGo cannot detect remote revocation while offline. For both GUI and command-line launches, the launcher core checks the selected account before preparing the game for launch and again before starting the game process. There is no build tag, setting or environment variable that bypasses it. Offline profiles cannot join servers or Realms that require authentication.

**Not included.** No third-party or custom capes, no cape or skin services other than the player's official profile, and no distribution of Minecraft game files. Game files are downloaded from Mojang's servers (or the BMCLAPI mirror of them) on the user's machine.

## 已有功能

- **原版**：浏览正式版与快照，安装游戏并在通过正版验证后启动；按版本需求自动发现或下载合适的 Java（Mojang 官方运行时），也可在设置中手动指定。
- **加载器**：安装 Fabric、Quilt、Forge、NeoForge、Legacy Fabric（支持 1.6.1 至 1.13.2 中的部分版本）和 Cleanroom 0.7.0+（仅 1.12.2）。
- **社区资源**：搜索并下载 Mod、整合包、数据包、资源包、光影，来源为 Modrinth 与 CurseForge。还可搜索 CurseForge 地图，下载后自动装入所选游戏版本的存档目录，同名存档会保留。搜索等 API 请求经 [MCIM](https://mod.mcimirror.top) 镜像（CurseForge API 只走 MCIM，Modrinth 可回退官方 API）；
  文件先从官方 CDN 下载，`cdn.modrinth.com` 与 `edge.forgecdn.net` 失败时再试 MCIM，其他 CDN 只直连；
  可按分类、游戏版本、加载器筛选，下载到实例时可一并下载必需的依赖；Mod 简介可显示 MCIM 提供的中文译文。
- **整合包**：Modrinth（.mrpack）与 CurseForge 整合包安装为新实例，也可从本地文件导入。
- **版本与内容管理**：卸载游戏版本和整合包实例；管理实例中的模组、光影、资源包和数据包（启用/禁用、删除、打开文件夹）。
- **下载**：按元数据提供的大小与哈希校验后才落盘，支持断点续传、游戏版本安装取消后续装、源卡住时换源或报错，走系统代理或手动设置的代理。
  游戏本体、依赖库、资源文件与 Mojang Java 运行时默认优先通过 [BMCLAPI](https://bmclapidoc.bangbang93.com)（bangbang93）下载，失败时自动回退至 Mojang 官方服务器。
- **界面**：自绘标题栏与像素字标题、页面切换动效；启动、版本、下载、任务、设置页；任务页显示总进度、速度、剩余文件与分步骤清单，下载结束弹出提示；外观可选跟随系统、浅色、深色。
- **自动更新**（v0.4.0 起）：启动时自动检查 GitHub 上的最新正式版，Windows/macOS 在“更多”页安装；更新包通过签名校验才会安装，更新后第一次启动时，如果新版本在显示任何窗口前就异常退出，下次打开会自动换回旧版。Linux 首批安装包仅提示下载。
- **命令行**：`minego-cli` 可列出版本与 Java、安装原版、启动实例，用于测试与排错。

**尚未提供**：代码签名与 Apple 公证、Intel Mac、Linux ARM64 的安装包。Linux x64 打包已接入，实际是否有包以 Release 附件为准。

## 安装

从 [GitHub Releases](https://github.com/SamuelChung2010/MineGo-Launcher/releases) 下载安装包（想校验的话，附件旁显示了 SHA-256）：

- **Windows x64**：`minego-launcher-setup-<版本>-amd64.exe`，每用户安装，无需管理员权限。安装包未代码签名，SmartScreen 可能提示“未知发布者”。
- **macOS Apple Silicon（实验性）**：`minego-launcher-<版本>-arm64.dmg`，需要 macOS 13 或更高版本。未经 Apple 公证，首次打开要在“系统设置 → 隐私与安全性”点“仍要打开”。

- **Linux x64（实验性，发布页有对应附件时）**：需 GTK 4.14+（例如 Ubuntu 24.04、Debian 13），运行 AppImage 需可用的 FUSE；登录需要 libsecret、D-Bus 会话和 Secret Service 密钥环。下载 AppImage 或 tar.gz 与同版本 `install.sh`，按 [Linux 安装说明](docs/releases/linux-x64.md) 校验后运行。无需 WebKitGTK。Linux 暂不支持应用内安装更新。

v0.3.0 及更早的版本没有自动更新，Windows/macOS 用户需要手动安装一次新版本；账户与设置会保留，之后就能自动更新。

安装、校验和卸载的详细步骤见 [docs/releases/v0.5.0.md](docs/releases/v0.5.0.md)。

## 打包

- 在 GitHub Actions 的 `main` 分支上手动运行 `Release (Alpha Packaging)` 工作流（`.github/workflows/release.yml`），会同时打包 Windows x64、macOS Apple Silicon 和 Linux x64，产物、许可证与 SHA256 在工作流的 artifact 中。更新签名私钥只在工作流的 `release` 环境里。
- 除安装包外，各平台都会多出 `*.tar.gz`、`update-*.json` 和可能的 `*.delta`。这些文件要和安装包一起上传到同一个 Release，否则已安装的版本检查不到更新（见 [ADR 0013](docs/decisions/0013-auto-update-mygo-updater.md)）。
- Linux 另需上传同次构建的 `install.sh`，供下载 tar.gz 的用户本地安装；AppImage 与 tar.gz 都是单独的签名产物，不能重新打包。Release 只上传安装包、Linux 安装脚本和上面的更新文件；许可证已在安装包内，SHA-256 由 GitHub 显示在附件旁，都不再单独上传。
- Release 正文写给普通用户，保持简短，以 [v0.4.0](https://github.com/SamuelChung2010/MineGo-Launcher/releases/tag/v0.4.0) 为样板：最上面是各平台的下载链接，然后是几条主要变化、安装提示、指向 `docs/releases/` 完整说明的链接和非官方声明。

## 构建与运行

需要 Go 1.27.4（`go.mod` 的 `toolchain` 会自动获取）与 git。

```powershell
go build ./...                       # 编译全部包
go test ./...                        # 单元测试（-race 需要 cgo 与 gcc）
go tool mygo dev                     # 运行桌面应用（./cmd/minego；MyGo CLI 由 go.mod 的 tool 指令锁定版本）
go run ./cmd/minego-cli versions     # 命令行工具：versions、java、install、launch
go run ./tools/devflow doctor        # 检查开发环境
```

## 文档

| 文件 | 内容 |
|---|---|
| [AGENTS.md](AGENTS.md) | 开发规范（所有 Agent 与开发者必须遵守） |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | 架构、模块边界、线程模型 |
| [docs/WORKFLOW.md](docs/WORKFLOW.md) | 任务、分支、工作树、审查与合并的操作手册 |
| [docs/TESTING.md](docs/TESTING.md) | 验证级别 L0–L3 与 CI |
| [docs/ROADMAP.md](docs/ROADMAP.md) | Alpha 范围、任务与时间线 |
| [docs/decisions/](docs/decisions/) | 架构决定记录（ADR） |
| [research/](research/) | 启动器库源码审计的归档（只读证据） |

## 许可证

MineGo 自有代码以 [MIT 许可证](LICENSE) 发布。少量文件改编自 BSD-2-Clause 的第三方代码，文件头写明来源；
第三方代码与依赖的许可证见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。二进制发行包须同时附带这两个文件。

## 声明

MineGo Launcher 不是 Minecraft 官方产品，未经 Mojang 或 Microsoft 批准，也与其无关。
NOT AN OFFICIAL MINECRAFT PRODUCT. NOT APPROVED BY OR ASSOCIATED WITH MOJANG OR MICROSOFT.
