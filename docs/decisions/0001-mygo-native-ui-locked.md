# 0001 UI 用 MyGo 原生 UI，锁定 v1.0.0-beta.8 到 Alpha 发布

- 状态：已采纳；锁定的版本由 [0012](0012-upgrade-mygo-beta15.md) 修订为 v1.0.0-beta.15
- 日期：2026-12-08；2026-12-09 升级到 v1.0.0-beta.8 并锁定；2026-12-10 升级到 v1.0.0-beta.10（见“修订”）
- 决定者：项目负责人（research/HANDOFF.md §3.1 D1、D2、D3、D7；2026-12-09 审核意见）

## 背景

MineGo 需要轻量、跨平台、纯 Go 的界面。MyGo（`github.com/egoist/mygo`）提供系统 WebView 与自绘原生 UI 两种窗口；
v1.0.0-beta.7 新增 ZStack、Intrinsic Sizing、响应式 Grid，修复多项主线程死锁与窗口问题（据发布说明摘要）。

## 决定

- 使用 MyGo **原生 UI**（`WindowOptions.Content` + 包 `ui`），不使用 WebView 前端。
- `go.mod` 精确锁定 `github.com/egoist/mygo v1.0.0-beta.8`，并以 `tool github.com/egoist/mygo/cmd/mygo` 锁定同版本 CLI
  （`go tool mygo dev/build/vet`）。Go 工具链锁定 `toolchain go1.27.4`（MyGo beta.8 要求 Go ≥ 1.27.3）。
- 只参考 beta.8 的源码、文档与示例（本机模块缓存：`go list -m -f '{{.Dir}}' github.com/egoist/mygo`），不混用 v0.x API。
- **Alpha 发布前不再升级。** 之后也仅当新版本修复了阻塞问题时升级，并经项目负责人同意；升级是共享契约改动，
  PR 中写明修复的阻塞问题，并对 UI 做回归（`mygo migrate-ui`、`mygo vet`、界面测试、实机窗口）。

## 理由

纯 Go、无 cgo、可从任一平台交叉编译全部桌面目标；原生 UI 不依赖 WebView2/WebKitGTK，Linux 只需 GTK 4；
自带无窗口的 `ui.NewTester` 与 `mygo vet`，满足“MyGo 原生 UI 基础测试”。Phase 0 已在 Windows 上验证界面测试与 vet 通过。

## 放弃的方案

WebView 前端（需要 Bun/Vite 工具链与 TypeScript 绑定，包体与依赖更重）；其他 Go GUI 框架（不在本项目评估范围，项目负责人已决定）。

## 影响

beta 版 API 可能变化，锁定版本把风险限制在主动升级时。GUI 代码集中在 `internal/gui`，Core 不受影响（ADR 0002）。

## 修订

**2026-12-09，升级到 v1.0.0-beta.8**（项目负责人决定，任务 #14）。这是一个稳定性版本，修复了 beta.7 上会影响本项目的问题：
Windows 输入法候选窗跟随输入位置、`ObserveInput` 能看到输入法组合的文字、`ui.Dynamic` 中的 `FocusBind` 不再 panic、
`List` 的滚动与 `KeepOffset`、Windows 首帧（DirectComposition）性能
（[发布说明](https://github.com/egoist/mygo/releases/tag/v1.0.0-beta.8)）。
MyGo 的依赖集合与 beta.7 相同（其 `go.mod` 未变）；`mygo migrate-ui` 报告无需迁移；本 ADR 引用的 API 与文档仍成立。
验证记录见 #14 及其 PR。

**2026-12-10，升级到 v1.0.0-beta.10**（项目负责人批准，任务 #44，理由与验证见 [ADR 0008](0008-upgrade-mygo-beta10.md)）。
上文“决定”中的 beta.8 改读为 beta.10；“Alpha 发布前不再升级”仍然有效，锁定的是 beta.10。

**2026-12-14，升级到 v1.0.0-beta.13**（项目负责人批准，任务 #89，见 [ADR 0010](0010-upgrade-mygo-beta13.md)）。
MyGo 与 CLI 同步锁定在 beta.13。Alpha 首版已发布，后续升级须项目负责人批准并附 ADR，仍须做 UI 回归。

**2026-12-18，升级到 v1.0.0-beta.14**（项目负责人批准，任务 #115，见 [ADR 0011](0011-upgrade-mygo-beta14.md)）。
MyGo 与 CLI 同步锁定在 beta.14。后续升级规则不变。

**2026-12-24，升级到 v1.0.0-beta.15**（项目负责人批准，任务 #119，见 [ADR 0012](0012-upgrade-mygo-beta15.md)）。
MyGo 与 CLI 同步锁定在 beta.15。后续升级规则不变。
