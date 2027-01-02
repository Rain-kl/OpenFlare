# Agent Note: 站内信的收件与转发边界

Status: implemented

## Problem

顶栏铃铛缺少持久收件记录，此前仅跟随临时 Toast 提示震动。若站内信详情页直接还原监控曲线、事件经过和最新业务状态，每接入一种业务就要维护专属查询与展示组件，并受观测数据过期影响。

## Decision

按[站内信与分级转发设计](../../../../docs/design/inbox-design.md)落地解耦方案：

- **通用消息模型与模块边界**：`internal/controlplane/inbox` 仅依赖 `internal/controlplane/identity`，在 `w_inbox_messages` 与 `w_inbox_recipients` 两张表中保存消息正文与每位活跃非系统管理员的独立收件关系（不回填历史、按 `(source, event_id)` 幂等去重、按 `created_at` 保留 90 天并分批清理）。
- **管理端读写分离**：`internal/apps/admin/inbox` 暴露 `/api/v1/admin/inbox/{summary,messages,messages/:id,messages/:id/read-state,read-all}`。`GET` 读取不产生已读副作用；详情加载成功后由前端每选中一次最多自动标为已读一次，支持改回未读；批量已读以列表快照返回的 `max_message_id` 为上界，防止误标新到达的未读消息。
- **分级转发与现有推送独立**：转发策略保存在 `w_system_configs` 的 `push_inbox_forwarding_policy`（默认关闭）。首次写入新消息后通过 `internal/listener.EmitInboxMessageCreated` 通知 `internal/apps/admin/push/inbox_forwarding.go`，复用既有 `push:send` 异步任务与通知历史；与已有直接事件推送路径独立，接口隐藏所有渠道凭据。
- **信号接入与前端收敛**：节点连接与健康事件在 `internal/platform/bootstrap/inbox.go` 订阅（跳过 `pending` 首次登记），任务完成回调仅在最终失败且排除 `push:send` 时发布；`internal/apps/openflare/node/observability_alerts.go` 在 API 进程内按既有阈值后台评估在线边缘节点（含独立的每核系统负载判定、状态去重、升级与 P3 恢复）。前端移除 Toast 触发的 `bell-ring-context`，由 `frontend/components/layout/inbox-bell.tsx`、`frontend/app/(main)/admin/inbox` 和 `frontend/app/(main)/admin/push/components/inbox-forwarding-tab.tsx` 承接。

## Alternatives considered

- 复用通知历史可以直接展示外发结果，但未外发的消息没有记录，多渠道还会生成多行。
- 将一次故障合并为可更新的会话便于回看经过，但需要维护状态机、已读版本和跨业务关联。当前改为在正文保存触发时的事实，排查时通过发布方提供的安全站内链接跳转业务页。

## Consequences

- **收益**：新增消息来源只需调用 `inbox.Publish` 提供通用字段，收件箱表结构、接口和详情组件无需修改；双管理员阅读状态与批量已读严格隔离；关闭转发不影响站内信收件。
- **代价与风险**：沿用进程内事件机制，进程在业务提交后、收信或转发入队前退出可能漏信或漏发；直接事件推送与站内信转发若同时命中同一目标可能产生重复通知，已在设置页明确提示。
