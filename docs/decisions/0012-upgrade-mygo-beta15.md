# 0012 MyGo 与 CLI 升级并锁定到 v1.0.0-beta.15

- 状态：已采纳
- 日期：2026-12-24
- 决定者：项目负责人（任务 #119：“要升的话可以顺便把应用自动升级功能给做了”）
- 修订：[0001](0001-mygo-native-ui-locked.md) 的锁定版本、[0011](0011-upgrade-mygo-beta14.md) 的锁定版本

## 背景

接下来要用 MyGo 自带的更新器做应用自动更新。beta.15 改了更新器的接口，并加固了更新包的处理，
所以先升级，避免在 beta.14 上写完再改。

## 决定

在 `go.mod` 中精确锁定 `github.com/egoist/mygo v1.0.0-beta.15`，保留
`tool github.com/egoist/mygo/cmd/mygo`，让 CLI 使用同一版本。本次升级不使用新 API，也不改界面代码。
后续升级仍须项目负责人批准并附 ADR，按共享契约流程审查并做 UI 回归。

## 理由与证据

- 更新器：`UpdaterModule.SetHTTPClient` 改为 `plugins/updater` 的 `updater.SetHTTPClient`，更新用的 HTTP 代码只链接进启用了更新的构建
  （[egoist/mygo#4249](https://github.com/egoist/mygo/pull/4249)）；读取安装目录改为分批（[#4183](https://github.com/egoist/mygo/pull/4183)）；
  校验更新包和差分包中的负数大小、偏移溢出与符号链接目标（[#4155](https://github.com/egoist/mygo/pull/4155)）。
- 凭据：Windows 的域策略不允许漫游凭据时，改为只保存在本机，不再直接失败（[#4043](https://github.com/egoist/mygo/pull/4043)）。
- 代理：修正 `netproxy` 对回环地址、IPv6 区域和协议名的判断，并避免通配规则匹配耗时过长（[#4156](https://github.com/egoist/mygo/pull/4156)）。
- 界面：窗口空闲时收缩共享字形图集（[#4112](https://github.com/egoist/mygo/pull/4112)）；用户滚动时取消未完成的滚动动画（[#4003](https://github.com/egoist/mygo/pull/4003)）。
- 兼容性：beta.14 到 beta.15 共 244 个提交。对 MineGo 用到的 5 个 MyGo 包运行 apidiff：`netproxy`、`style`、`plugins/automation`
  没有不兼容；`mygo` 移除了 `Protocol`、`ProtocolModule`、`FileServer` 和 `UpdaterModule.SetHTTPClient`；`ui` 移除了 `Element.Access`、
  `Tester.Access`，并改了 `Element.AccessChildren`、树形列表的几个方法、`NewEngineVideoPlayer` 和 `NumberInput` 的签名。
  MineGo 没有用到这些 API，Go 代码不需要适配。
- 依赖与许可证：两个版本的 LICENSE 没有变化。MyGo 的 `go.mod` 仍依赖 `golang.org/x/net`，但 MineGo 各目标的构建都不再链接它，已从
  THIRD_PARTY_NOTICES.md 移除；同时把 `golang.org/x/image` 的平台更正为全部。Windows 构建链接的第三方模块从 6 个变成 5 个，
  仍满足 `release.yml` 的下限 5。
- 体积：`-s -w` 构建的 Windows 可执行文件从 20.87 MB 变为 21.22 MB，macOS arm64 从 18.71 MB 变为 18.86 MB。
- 验证：分级验证结果见 #119 关联的 PR。

## 放弃的方案

- 继续使用 beta.14：自动更新会写在已经移除的接口上，也拿不到更新包处理的加固。
- 等待下一个版本：没有查到 beta.15 中影响 MineGo 的回归，没有必要等。

## 影响与回滚

最低系统要求不变（macOS 13）。已保存的凭据格式不变，不需要迁移。

如果发现回归，revert #119 的 squash 提交，即可恢复 beta.14 和原来的 CLI。自动更新依赖 beta.15，需要先 revert。
