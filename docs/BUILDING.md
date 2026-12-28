# 构建与打包

给开发者看的说明。只想玩游戏的话，直接从 [GitHub Releases](https://github.com/SamuelChung2010/MineGo-Launcher/releases/latest) 下载安装包就行。

## 构建与运行

需要 Go 1.27.4（`go.mod` 的 `toolchain` 会自动获取）与 git。

```powershell
go build ./...                       # 编译全部包
go test ./...                        # 单元测试（-race 需要 cgo 与 gcc）
go tool mygo dev                     # 运行桌面应用（./cmd/minego；MyGo CLI 由 go.mod 的 tool 指令锁定版本）
go run ./cmd/minego-cli versions     # 命令行工具：versions、java、install、launch
go run ./tools/devflow doctor        # 检查开发环境
```

## 打包

- 在 GitHub Actions 的 `main` 分支上手动运行 `Release (Alpha Packaging)` 工作流（`.github/workflows/release.yml`），会同时打包 Windows x64、macOS Apple Silicon 和 Linux x64，产物、许可证与 SHA256 在工作流的 artifact 中。更新签名私钥只在工作流的 `release` 环境里。
- 除安装包外，各平台都会多出 `*.tar.gz`、`update-*.json` 和可能的 `*.delta`。这些文件要和安装包一起上传到同一个 Release，否则已安装的版本检查不到更新（见 [ADR 0013](decisions/0013-auto-update-mygo-updater.md)）。
- Linux 另需上传同次构建的 `install.sh`，供下载 tar.gz 的用户本地安装；AppImage 与 tar.gz 都是单独的签名产物，不能重新打包。Release 只上传安装包、Linux 安装脚本和上面的更新文件；许可证已在安装包内，SHA-256 由 GitHub 显示在附件旁，都不再单独上传。
- Release 正文写给普通用户，保持简短，以 [v0.4.0](https://github.com/SamuelChung2010/MineGo-Launcher/releases/tag/v0.4.0) 为样板：最上面是各平台的下载链接，然后是几条主要变化、安装提示、指向 `docs/releases/` 完整说明的链接和非官方声明。
