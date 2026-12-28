# MineGo Launcher

**免费、开源、轻量的 Minecraft Java 版启动器。** 装游戏、装模组、下地图，都在一个窗口里完成。

> MineGo Launcher 不是 Minecraft 官方产品，未经 Mojang 或 Microsoft 批准，也与其无关。
> NOT AN OFFICIAL MINECRAFT PRODUCT. NOT APPROVED BY OR ASSOCIATED WITH MOJANG OR MICROSOFT.

**[⬇ 下载最新版](https://github.com/SamuelChung2010/MineGo-Launcher/releases/latest)** · [怎么安装](#安装) · [使用前要知道](#使用前要知道) · [English](#english)

![MineGo 界面演示：安装游戏版本，浏览 Mod、整合包、数据包、资源包、光影包和地图](docs/images/minego-demo.gif)

*v0.5.0 界面演示。账户、安装进度和部分加载器状态是示例，请以软件里显示的为准。*

## 能做什么

- **一键装游戏**：正式版和快照都能装，需要的 Java 会自动准备好。
- **多种模组加载器可选**：Fabric、Quilt、Forge、NeoForge，还有给老版本用的 Legacy Fabric（1.6.1 到 1.13.2 的部分版本）和 Cleanroom（1.12.2）。每个游戏版本能装哪些，安装页会列出来。
- **直接搜索和下载资源**：Mod、整合包、光影、资源包和数据包来自 Modrinth 和 CurseForge，地图来自 CurseForge。很多简介有中文翻译。
- **装模组更省心**：可以顺便装好它依赖的其他模组；地图下载后会自动放进存档。
- **整合包一键安装**：在线搜索，或者导入电脑里的整合包文件（Modrinth 或 CurseForge 格式）。
- **下载更稳**：下载游戏时默认使用国内镜像，连不上会自动换回官方源；中途断了可以接着下载，文件会自动检查有没有损坏。
- **管理很方便**：卸载版本、开关或删除模组、更换皮肤和披风，都不用自己翻文件夹。
- **界面清爽**：有浅色和深色两种外观，也可以跟随系统。
- **自动更新**：Windows 和 Mac 上有新版本时，在“更多”页点一下就能更新。

部分功能从 v0.5.0 开始提供（地图下载、Legacy Fabric、Cleanroom、Linux 版），下载时请看发布页写的版本号。

## 安装

所有安装包都在[发布页](https://github.com/SamuelChung2010/MineGo-Launcher/releases/latest)，请只从那里下载。

| 你的电脑 | 下载哪个文件 | 怎么装 |
|---|---|---|
| **Windows 10/11**（64 位） | `minego-launcher-setup-…-amd64.exe` | 双击运行，不需要管理员权限 |
| **Mac**（Apple 芯片，macOS 13 或更高，实验性） | `minego-launcher-…-arm64.dmg` | 打开后把 MineGo Launcher 拖进“应用程序” |
| **Linux**（64 位，实验性，v0.5.0 起） | `minego-launcher-…-x86_64.AppImage` | 看 [Linux 安装说明](docs/releases/linux-x64.md)。打不开 AppImage 时可以改用 tar.gz；有新版本时要自己下载 |

**第一次打开时，系统可能会拦一下。** Windows 版还没有代码签名，Mac 版还没有经过 Apple 公证。继续之前，请先确认文件是从上面的发布页下载的，并按[对应版本的说明](docs/releases/)核对一下，一致再打开：

- **Windows** 提示“未知发布者”：点“更多信息”，再点“仍要运行”。
- **Mac** 提示无法打开：先关掉提示，再到“系统设置 → 隐私与安全性”，点“仍要打开”。

如果核对结果不一致，或者系统说文件“已损坏”、含有恶意软件，请不要打开，删掉它并[告诉我们](https://github.com/SamuelChung2010/MineGo-Launcher/issues)。

更详细的安装、核对和卸载步骤，请看你下载的那个版本的说明：[v0.5.0](docs/releases/v0.5.0.md)、[v0.4.0](docs/releases/v0.4.0.md)。

目前没有 Intel 芯片 Mac 和 ARM 版 Windows、Linux 的安装包。

## 使用前要知道

- **需要正版账户。** 请用买过 Minecraft Java 版的微软账户登录，验证通过后才能进入游戏。
- **离线玩也要先验证一次。** 离线玩家名要绑定到一个验证过的微软账户，而且不能进入需要正版验证的服务器和 Realms。
- **MineGo 看不到你的密码。** 登录在微软官方网页上完成，登录凭据只保存在你电脑的系统凭据库里。
- **删除版本前先备份存档。** 存档和模组可能就放在这个版本的文件夹里，会跟着一起删掉。
- **有些 Mod、整合包和地图要自己去网站下载。** 这是因为作者不允许在其他软件里下载。
- **还在用 v0.3.0 或更早的版本？** 需要手动安装一次新版，之后就能自动更新，账户和设置会保留。

遇到问题，可以先看[各版本的说明和已知问题](docs/releases/)，或者到 [Issues](https://github.com/SamuelChung2010/MineGo-Launcher/issues) 告诉我们。

## 登录与正版验证

1. 在“启动”页选“正版”，点“微软登录”。
2. 在打开的微软官方页面输入 MineGo 显示的代码，然后登录。请只在微软官方页面输入代码。
3. MineGo 会检查账户有没有 Minecraft Java 版，通过后就能启动游戏。以后会自动续期，一般不用重新登录。

**离线玩**：先登录微软账户，再打开“离线”，输入玩家名，选择所属账户，点“绑定”。离线时，MineGo 只检查电脑上保存的验证结果。如果你移除了这个微软账户，或者之后联网验证时发现它已失效，绑定的玩家名会锁住，重新登录原来的账户就能恢复。想换绑到别的账户，要先登录原账户，再在“离线”里点“移除”。

**皮肤和披风**：在“正版”里选“皮肤”，可以上传皮肤（64×64 或 64×32 的 PNG，最大 1 MiB）、恢复默认皮肤，或者切换你已经拥有的披风。

MineGo 使用自己的微软应用 ID，已获得 Minecraft API 授权。它不支持 authlib-injector 等第三方登录，也不提供第三方披风。游戏文件由你的电脑直接从 Mojang 或 BMCLAPI 镜像下载，MineGo 不分发游戏文件。

## English

MineGo Launcher is a free, open-source and lightweight launcher for Minecraft: Java Edition on Windows, macOS (Apple silicon, experimental) and Linux (x64, experimental, from v0.5.0). It installs the game, mod loaders, mods, modpacks, shaders and maps. The interface is in Chinese. A Microsoft account that owns Minecraft: Java Edition is required. Download it from [GitHub Releases](https://github.com/SamuelChung2010/MineGo-Launcher/releases/latest).

### Microsoft sign-in and ownership verification (English)

MineGo Launcher is an independent, free and open-source (MIT) launcher for Minecraft: Java Edition. It is not an official Minecraft product and is not approved by or associated with Mojang or Microsoft. This section describes how the launcher authenticates players, for reviewers and users who do not read Chinese. The implementation is in [`core/account/microsoft.go`](core/account/microsoft.go), [`core/account/manager.go`](core/account/manager.go) and [`core/account/offline.go`](core/account/offline.go).

**Status:** MineGo's application ID is approved for the Minecraft Services API. The flow below has shipped since v0.2.0-beta.1. Downloadable installers are the Latest release on [GitHub Releases](https://github.com/SamuelChung2010/MineGo-Launcher/releases).

**Application identity.** MineGo uses its own Azure application (public client ID `92b5e2aa-887e-480f-9f4c-d519d1f518ae`, defined in [`internal/version/version.go`](internal/version/version.go)). It does not use borrowed application IDs, authlib-injector, or any third-party authentication service.

**Sign-in flow.**

1. The user clicks "Microsoft sign-in". MineGo starts the OAuth 2.0 device code flow at `https://login.microsoftonline.com/consumers/oauth2/v2.0/` with scope `XboxLive.signin offline_access`, and shows the code together with the official Microsoft verification page (`https://www.microsoft.com/link`). The user signs in on Microsoft's own page in their browser. MineGo never sees, asks for or stores the password.
2. MineGo exchanges the Microsoft token for an Xbox Live token (`user.auth.xboxlive.com`), then an XSTS token for `rp://api.minecraftservices.com/` (`xsts.auth.xboxlive.com`), then a Minecraft access token (`api.minecraftservices.com/authentication/login_with_xbox`).
3. It checks ownership of Minecraft: Java Edition (`/entitlements/mcstore`) and reads the player profile (`/minecraft/profile`). The account is marked as verified only if both succeed. Clear errors are shown for an unapproved application, missing ownership, a missing profile, Xbox account problems and an expired refresh token.
4. The Microsoft refresh token and the Minecraft access token are stored only in the operating system's credential store (Windows Credential Manager, macOS Keychain, or Linux Secret Service via libsecret). They are never written to settings files, logs or events, and they are redacted from the recorded launch command. Tokens are refreshed and ownership is re-checked when a Microsoft account launches with an expiring token. If the refresh shows that the account no longer owns the game, has no profile, or the refresh token was revoked, the stored session is deleted, which also locks the offline names bound to it.

**Skins and capes.** Verified players can upload a classic or slim PNG (64×64 or 64×32, up to 1 MiB), reset their skin, or select or hide an owned cape. Changes go exclusively through Minecraft Services. Avatars use only official textures from `https://textures.minecraft.net/`. Offline profiles and failed loads show the default avatar.

**Offline profiles.** Gameplay requires verified ownership. An offline player name can only be created by binding it to a specific Microsoft account that has passed the ownership check above. Offline launches check the bound account's stored session locally without contacting Microsoft. Removing that account, or clearing its local session (which also happens when a refresh confirms the account no longer owns the game or the refresh token was revoked), locks every offline name bound to it; another account cannot unlock or take it over. MineGo cannot detect remote revocation while offline. For both GUI and command-line launches, the launcher core checks the selected account before preparing the game for launch and again before starting the game process. There is no build tag, setting or environment variable that bypasses it. Offline profiles cannot join servers or Realms that require authentication.

**Not included.** No third-party or custom capes, no cape or skin services other than the player's official profile, and no distribution of Minecraft game files. Game files are downloaded from Mojang's servers (or the BMCLAPI mirror of them) on the user's machine.

## 开发者

MineGo 用 Go 和 [MyGo](https://github.com/egoist/mygo) 原生界面编写，启动核心（`core/`）不依赖界面框架。想从源码运行，装好 Go 和 git 后执行 `go tool mygo dev`，详细步骤见 [docs/BUILDING.md](docs/BUILDING.md)。

### 文档

| 文件 | 内容 |
|---|---|
| [AGENTS.md](AGENTS.md) | 开发规范（所有 Agent 与开发者必须遵守） |
| [docs/BUILDING.md](docs/BUILDING.md) | 怎样从源码构建、运行和打包 |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | 架构、模块边界、线程模型 |
| [docs/WORKFLOW.md](docs/WORKFLOW.md) | 任务、分支、工作树、审查与合并的操作手册 |
| [docs/TESTING.md](docs/TESTING.md) | 验证级别 L0–L3 与 CI |
| [docs/ROADMAP.md](docs/ROADMAP.md) | Alpha 范围、任务与时间线 |
| [docs/decisions/](docs/decisions/) | 架构决定记录（ADR） |
| [research/](research/) | 启动器库源码审计的归档（只读证据） |

## 致谢

- [BMCLAPI](https://bmclapidoc.bangbang93.com)（bangbang93）：游戏文件的国内镜像。
- [MCIM](https://mod.mcimirror.top)：Modrinth 和 CurseForge 的国内镜像，以及简介的中文翻译。

## 许可证

MineGo 自有代码以 [MIT 许可证](LICENSE) 发布。少量文件改编自 BSD-2-Clause 的第三方代码，文件头写明来源；
第三方代码与依赖的许可证见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。二进制发行包须同时附带这两个文件。
