# 远程执行未开启提示与 Redis 有界历史存储 (2026-12-08)

## 设计决策

1. **鉴权状态查询端点 (`GET /api/v1/d/remote-exec/status`)**：
   - 将 `enable_webshell` 与 `demo_mode` 状态收敛在受管理员鉴权保护的 `/api/v1/d/remote-exec/status` 接口，避免向未登录的 `/api/v1/config/public` 暴露服务端是否开放远程命令执行。
   - 前端 `/nodes/exec` 通过 `usePublicConfig()` 先识别 `demo_mode`，在非演示模式下调用 `ExecService.getStatus()`；未开启或处于演示模式时跳过节点列表与历史任务请求，整页渲染 `EmptyStateWithBorder`（对齐 `/network-tools/quality` 未开启样式），并明确提示 `config.yaml` 顶层配置 `enable_webshell: true` 或环境变量 `ENABLE_WEBSHELL=true` 及重启要求（演示模式下额外提示需关闭 `demo_mode`）。

2. **Redis 独占执行历史与 20 条上限**：
   - 执行历史不再写入关系数据库，移除 `nodeops` 中的 SQL 持久化实现与夹具，并通过双端 Goose 迁移（`202612080001_drop_exec_task_tables.sql`）删除 `of_exec_task_results` 与 `of_exec_tasks`，同时从 `system:cleanup` 移除原 30 天 SQL 过期清理。
   - 所有执行任务键均使用同一 `{exec}` Hash Tag（`openflare:{exec}:history`、`openflare:{exec}:task:<task_id>`、`openflare:{exec}:results:<task_id>`），兼容 Redis Standalone / Sentinel / Cluster。
   - 写入时先写任务元数据与各节点结果 Hash，再通过单键 Lua 脚本 `LPUSH` + `LRANGE 20 -1` + `LTRIM 0 19`，并回收溢出任务的元数据与结果键，保证列表严格不超过 20 条且无孤儿键残留。
   - 节点回传结果通过单键 Lua 脚本原子校验 `HEXISTS` 并 `HSET` 对应 `client` 字段，多节点并发回报不会相互覆盖。
