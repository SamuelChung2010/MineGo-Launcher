# 架构决策记录（ADR）

记录**已经做出**的重要决定、理由和放弃的方案，让任何 Agent 不必重新讨论。状态：提议 / 已采纳 / 已替代（注明被哪一条替代）。
新决定：复制下方模板，编号递增，作为共享契约改动走 PR（AGENTS.md §5）。项目负责人的决定以其原话或 Issue 链接为准。

| 编号 | 决定 | 状态 |
|---|---|---|
| [0001](0001-mygo-native-ui-locked.md) | UI 用 MyGo 原生 UI，锁定 v1.0.0-beta.8 到 Alpha 发布 | 已采纳（项目负责人，2026-12-08；2026-12-09 升级到 beta.8；2026-12-10 由 0008 升级到 beta.10；2026-12-14 由 0010 升级到 beta.13；2026-12-18 由 0011 升级到 beta.14；2026-12-24 由 0012 升级到 beta.15） |
| [0002](0002-core-independent-single-module.md) | Core 独立于 UI：单 Go module + 导入规则检查 | 已采纳（Phase 0） |
| [0003](0003-reuse-strategy.md) | 方案 C：摘取已验证的 BSD-2 代码，自建 MineGo Core | 已采纳（项目负责人，2026-12-08） |
| [0004](0004-event-aggregation-and-ui-rate-limit.md) | 事件总线后台聚合 + 订阅端限频 + 每批一次 Post | 已采纳（项目负责人确认方向，Phase 0 定细节） |
| [0005](0005-github-issues-task-source.md) | GitHub Issues 是任务唯一来源；Issue 号即任务号；状态用标签 | 已采纳（Phase 0；2026-12-24 由 [0014](0014-merge-autoclose-decouple-cleanup.md) 修订合并后关单流程） |
| [0006](0006-worktree-lifecycle.md) | 一任务一分支一工作树；devflow 管理；按 PR 判断合并 | 已采纳（Phase 0；2026-12-24 由 [0014](0014-merge-autoclose-decouple-cleanup.md) 解除 cleanup 与 Issue 状态的耦合） |
| [0007](0007-review-and-main-protection.md) | 共用 GitHub 身份下的审查记录；私有仓库的 main 保护替代流程 | 已采纳（Phase 0） |
| [0008](0008-upgrade-mygo-beta10.md) | Alpha 前升级 MyGo 到 v1.0.0-beta.10 并锁定（修订 0001 的版本） | 已采纳（项目负责人，2026-12-10） |
| [0009](0009-community-content-via-mcim.md) | 社区资源只经 MCIM（Modrinth 失败回退官方，CurseForge 不回退）；User-Agent 为 `MineGo/<版本>` | 已采纳（项目负责人，2026-12-11） |
| [0010](0010-upgrade-mygo-beta13.md) | MyGo 与 CLI 升级并锁定到 v1.0.0-beta.13（修订 0001、0008） | 已采纳（项目负责人，2026-12-14） |
| [0011](0011-upgrade-mygo-beta14.md) | MyGo 与 CLI 升级并锁定到 v1.0.0-beta.14（修订 0001、0010） | 已采纳（项目负责人，2026-12-18） |
| [0012](0012-upgrade-mygo-beta15.md) | MyGo 与 CLI 升级并锁定到 v1.0.0-beta.15（修订 0001、0011） | 已采纳（项目负责人，2026-12-24） |
| [0013](0013-auto-update-mygo-updater.md) | 自动更新用 MyGo 自带的更新器，更新包用 Ed25519 签名，从 GitHub 最新 Release 获取 | 提议（待项目负责人批准合并） |
| [0014](0014-merge-autoclose-decouple-cleanup.md) | 合并后自动关闭 Issue，本机清理不再改 Issue 状态（修订 0005、0006） | 已采纳（项目负责人，2026-12-24） |
| [0015](0015-macos-one-keychain-item.md) | macOS 上每个账户在钥匙串中只存一条记录，直接调用 Security 框架写入 | 提议（待项目负责人批准合并） |

## 模板

```markdown
# NNNN 标题

- 状态：提议 | 已采纳 | 已替代（→ NNNN）
- 日期：YYYY-MM-DD
- 决定者：

## 背景
## 决定
## 理由
## 放弃的方案
## 影响
```
