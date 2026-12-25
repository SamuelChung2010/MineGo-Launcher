# 0006 一任务一分支一工作树；devflow 管理；按 PR 判断合并

- 状态：已采纳
- 日期：2026-12-08
- 决定者：Phase 0（落实简报第 7 节）

## 决定

- 工作树只由 `devflow start` 创建或登记（`-adopt` 接收 Agent 工具自建的工作树），默认位置 `<主 clone>/../MineGo-worktrees/NNN-slug`。
- 创建时 `git worktree lock --reason "minego #N agent=A machine=M"`：防止误删和误 prune，锁原因即归属记录；
  分支归属另记在 clone 的 git config（`branch.<b>.minego-issue/agent/machine`）。
- 创建后立即推送分支：另一台机器 `devflow start` 看到 origin 上已有同号分支就拒绝，防止跨机器重复执行。
- 回收由 `devflow cleanup` 完成：**PR 已合并**且本地分支提交都在 PR head 之中、工作树干净、锁属于本任务，才 `git worktree remove`
  与 `git branch -D`。不使用“是否为 main 的祖先”（Squash Merge 后不成立）。从不使用 `--force`。
- 工具用 Go 编写（`tools/devflow`），因为每台开发机必然有 Go，Windows/macOS/Linux 一份实现；只调用 git 与 gh。

## 理由

PowerShell 与 bash 两套脚本难以保持一致（Windows PowerShell 5.1 还要求非 ASCII 脚本带 BOM）；Go 工具可单元测试（解析与安全判断都有测试）。
锁 + 推送占位 + Issue 记录三者组合，覆盖了本机误删、跨机重复、归属不明三类问题。

## 影响

Agent 必须通过 devflow 开始与结束任务；`devflow status` 是每日巡检入口。

## 2026-12-24 修订（#126）

各 Agent 没有统一的会话退出事件。采用本机自愿启用的回收检查，避免每次结束任务都要手动登记释放。
成功的 start 和 assign 触发与 `cleanup -auto` 相同的检查。未实测的平台只报告，试点每次最多回收一个任务。

旧锁无法区分接管与创建。新版 start 只为默认目录下新建的工作树在 Git 管理目录写入 `minego-created`，
随工作树登记一起移除。没有标记时保留。自动回收要求任务关闭且 done、无其他打开的任务 PR、
合入 main 超过 24 小时且提交完全相同。手动回收允许的祖先关系不足以触发自动回收。

检查忽略文件、索引和 Git 操作，删除前复核。用 `git worktree move` 同步改名和登记，在 Windows 探测占用，
然后普通移除并按预期旧提交原子删除本地引用。目录已丢失时仅处理可确认的带锁登记和分支。
改名无法保证识别未保存的编辑，故保留本机开关、时间缓冲和日志。远程分支与 Issue 状态均不受影响。
