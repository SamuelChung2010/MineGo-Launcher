# 0014 合并后自动关闭 Issue，本机清理不再改 Issue 状态

- 状态：已采纳（项目负责人于 2026-12-24 在 #124 评论中批准规则变更；随 #124 PR 合并生效）
- 日期：2026-12-24
- 决定者：项目负责人（[Issue #124](https://github.com/SamuelChung2010/MineGo/issues/124)）
- 修订：[0005](0005-github-issues-task-source.md)（“清理后才关闭”的决定）与 [0006](0006-worktree-lifecycle.md)（`devflow cleanup` 不再写 Issue 标签或关闭 Issue）

## 背景

ADR 0005 原先约定 PR 合并后只标 `status:merged`，由任务所在机器运行 `devflow cleanup` 回收工作树后再标 `status:done` 并关闭 Issue。实际协作中出现两个问题：

1. 多台机器（含云端会话）协作时，若原机器离线或未及时清理，已完成合并的任务长期滞留在 Open 状态，阻塞全局状态判断。
2. `devflow cleanup` 同时承担“本机回收”和“远程关单”两个职责，且先改 `status:cleanup` 再改回 `status:done`，在 Issue 已关闭或中途失败时会造成标签不一致。

## 决定

1. **最终 PR 合入 `main` 后由 `Task status` 工作流自动关闭 Issue**：
   - 仅处理同仓库（`head.repo.full_name == repository`）且目标为 `main` 的任务分支（`task/NNN-slug`）PR。
   - 默认在合并时写 `status:done`、关闭 Issue（`completed`）并留言；不再经过 `status:cleanup`。
   - 例外不关闭：
     - Issue 为 `status:blocked` 或 `status:cancelled`：不改标签、不关闭，留言提醒协调者；
     - Issue 带 `keep-open` 标签（分阶段交付、发版等合并后还有步骤的任务）：标 `status:merged` 并保持打开（不占机器名额）；
     - Issue 带 `needs-real-machine` 标签且 PR 正文 `L3 实机` 未勾选：标 `status:merged`、保持打开，并留言“等待实机验收”，验收完成后由协调者改为 `status:done` 并关闭；若 L3 已勾选且无其他阻止条件，则正常关闭；
     - 同一任务仍有其他同仓库打开的 PR：不改 `status:done`、不关闭，留言列出仍打开的 PR。
2. **先读 Issue 实际状态，按分支串行并发，保证乱序/重放幂等与失败可重跑**：
   - 工作流按 PR 源分支分组（`concurrency.group: task-status-${{ github.event.pull_request.head.ref }}`, `cancel-in-progress: false`），避免不同 PR 的并发事件在排队时互相取消导致丢失合并事件。
   - 先读取 Issue 的实际 `state` 与 `labels`。已关闭的 Issue 不会被迟到的 `opened`/`reopened`/`ready_for_review`/`converted_to_draft` 事件改回；重复合并事件对已关闭且 `status:done` 的 Issue 直接跳过。
   - 开放的 `status:merged` Issue 不再视为受保护状态：任务后续再开 PR 或标为 ready 时，工作流可将其切换回 `status:in-progress` 或 `status:review`。
   - `status:done` 写入、`gh issue close` 失败都会让工作流非零退出，可安全重跑完成关单。
3. **`devflow cleanup` 与任务状态解耦**：
   - `devflow cleanup` 只回收本机工作树、本地分支和（安全时）残留远程分支，不再修改 Issue 标签、不再关闭 Issue。
   - 清理完成后在 Issue 留一条记录评论；评论失败仅警告，不算清理失败。
   - 已取消任务的判断（`CLOSED` PR 且 `status:cancelled`）沿用不变。
4. **`devflow status` 区分“已交付，待本机回收”和“需要人工核对”**：
   - 已关闭且为 `status:done`（或旧版已关闭的 `status:merged`/`status:cleanup`）的本地已合并分支归入“已交付，待本机回收”，并过滤 `not pushed`/`stale branch` 噪声（保留 `unpushed commits`）。
   - 仍打开的 `status:merged` 任务归入“需要人工核对”中的 `waiting follow-up`（等待后续 PR 或实机验收），而非“已交付，待本机回收”。
   - 其余状态不一致情况（如 Issue 仍打开但不是 `status:merged`、或已关闭但标签不是 `done`/`merged`/`cleanup`）归入“需要人工核对”。
5. **继续使用 `Refs #N`，CI 仍禁止关闭关键字**：关单只由 `Task status` 工作流负责，避免 PR 合并绕过 `keep-open`、`needs-real-machine`、其他打开 PR 和 `blocked`/`cancelled` 检查。
6. **保留并重新定义 `status:merged`**：不批量改写历史标签，不删除 `status:merged`、`status:cleanup`；`status:merged` 用于等待后续 PR 或实机验收的开放任务，`status:cleanup` 留作 Legacy 识别旧任务。

## 理由

- “默认关闭、例外打 `keep-open`”比在 PR 正文新增 `Final-Task: #N` 字段和 CI 校验更简单：已合并的 56 个任务中只有 #104 存在两个合并 PR；极少数误关可重开 Issue。
- 把任务完成状态与本机磁盘回收解耦后，原机器离线不再影响看板准确性；各机器随时可用 `devflow status` 与 `devflow cleanup` 回收遗留工作树。

## 放弃的方案

- PR 正文写 `Final-Task: #N` 并增加 CI 校验：增加模板负担与误漏风险，收益不足。
- 在 `devflow cleanup` 中继续尝试关闭或回写标签：与工作流重复，且可能把已关闭 Issue 临时改回 `status:cleanup`。
- 删除 `status:merged`、`status:cleanup`：会影响识别历史任务与兼容旧记录。

## 影响

- 各开发机在执行 `devflow cleanup` 前应先更新主 clone（旧版 `devflow cleanup` 会临时把已关闭的 `status:done` Issue 改为 `status:cleanup` 再改回）。
- 分阶段交付或多次合并的任务（如发版任务），负责人/协调者在合并前需给 Issue 打上 `keep-open` 标签，最终 PR 合并前移除。
- `Task status` 工作流的实际自动关单需在本 PR 合并后的下一个真实任务中确认（L2）。
