# Linux x64 安装说明（首批实验性安装包，#140）

以 GitHub Release 实际附件为准，本说明不表示已发布 Linux 包。与 Windows/macOS 的安装步骤互不影响。

## 系统要求

- x86_64 Linux 桌面，GTK 4.14 或更新版本（例如 Ubuntu 24.04、Debian 13）；不需要 WebKitGTK。
- AppImage 需正常的 FUSE 环境（不同发行版的 FUSE 组件不尽相同）；没有 FUSE 时优先选 tar.gz。
- 微软账号登录和保持登录需 libsecret、D-Bus 用户会话、可用且已解锁的 Secret Service 密钥环（如 GNOME Keyring 或 KWallet）。没有密钥环时不会降级为明文凭据。
- 建议安装中文字体（如 Noto CJK）。

## 安装与校验

下方命令中的 `VERSION` 替换为下载文件实际版本号。

从 [GitHub Releases](https://github.com/SamuelChung2010/MineGo-Launcher/releases/latest) 下载同一次发布的文件。用 SHA-256 校验每个下载文件与 GitHub 附件所显示的摘要一致；如果获得同次构建的 SHA256SUMS-linux.txt，也可逐项核对。摘要不一致时不要运行。

### AppImage

```sh
sha256sum minego-launcher-VERSION-linux-x86_64.AppImage
chmod +x minego-launcher-VERSION-linux-x86_64.AppImage
./minego-launcher-VERSION-linux-x86_64.AppImage
```

若 FUSE 无法挂载，使用下方 tar.gz 方式。不要以 root 身份运行。

### tar.gz

同时下载同版本的 `minego-launcher-VERSION-linux-amd64.tar.gz` 和 `install.sh`。MyGo 生成的签名 tar.gz 与脚本是独立文件；不要重新打包签名归档。

```sh
sha256sum install.sh minego-launcher-VERSION-linux-amd64.tar.gz
# 确认两个摘要均与发布页一致后执行：
sh install.sh minego-launcher-VERSION-linux-amd64.tar.gz
```

安装至当前用户的 `~/.local/minego-launcher.app`，并注册应用菜单入口。无需 sudo。卸载可用同版本脚本 `sh install.sh --uninstall`，保留用户数据。

## 更新及限制

Linux 首批安装包会检查版本并提示前往发布页；应用内安装暂时关闭。下载和校验新 AppImage 后，在旧程序退出时手动替换；tar.gz 版退出后用同版本脚本重新安装。不要删除 `~/.config/MineGo` 或游戏目录。Windows/macOS 的应用内更新不受影响。

真正的 Linux x64 桌面、FUSE、微软登录与保持登录、Java 下载及 26.4/1.12.2 游戏主菜单、中文输入/缩放/深浅色和应用内更新仍需 L3 验收。云机初步检查不能代替实机。
