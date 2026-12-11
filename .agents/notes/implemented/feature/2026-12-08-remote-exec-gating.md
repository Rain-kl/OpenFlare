# Agent Note: 远程执行开关与执行历史存储

Status: implemented

## Problem

远程命令执行是高危能力，但开关的暴露方式本身有信息泄露：把 `enable_webshell` 放进未登录的 `/api/v1/config/public`，等于向任何人广播"这台实例开放了远程执行"。

执行历史也存在过度设计：每次命令的结果写进关系库 `of_exec_tasks` / `of_exec_task_results`，需要保留期清理、迁移与索引，而实际使用场景只是"看最近执行过什么"。

## Decision

### 开关在启动时快照

Server 启动时读取顶层 `enable_webshell`，Viper 把 `ENABLE_WEBSHELL` 绑到同一配置键，默认 `false`，**运行期使用启动时的配置快照**。

控制台与自动化接口共用 `exec.RunCommand`，该入口在节点查询与任务写入之前就拒绝远程执行：控制台与自动化 REST 返回 403，MCP 返回工具错误。WebSocket 下发与 Redis 转发到本地节点时都检查当前实例的开关；跨实例下发要求"接收请求的实例"与"连接节点的实例"**都**启用。

已有任务可继续查询与删除，节点可回传重启前下发任务的结果。

### 状态查询走鉴权接口

`enable_webshell` 与 `demo_mode` 收敛在受管理员鉴权保护的 `GET /api/v1/d/remote-exec/status`，不再进公共配置。前端 `/nodes/exec` 先用 `usePublicConfig()` 识别 `demo_mode`，非演示模式下调 `ExecService.getStatus()`；未开启或演示模式下跳过节点列表与历史任务请求，整页渲染 `EmptyStateWithBorder`（对齐 `/network-tools/quality` 未开启样式），并明确提示 `config.yaml` 顶层 `enable_webshell: true` 或 `ENABLE_WEBSHELL=true` 及重启要求（演示模式额外提示需关闭 `demo_mode`）。

### 执行历史进 Redis，上限 20 条

执行历史不再写关系库：移除 `nodeops` 中的 SQL 持久化实现与夹具，双端 Goose 迁移 `202612080001_drop_exec_task_tables.sql` 删除 `of_exec_task_results` 与 `of_exec_tasks`，并从 `system:cleanup` 移除原 30 天 SQL 过期清理。

所有执行任务键使用同一 `{exec}` Hash Tag（`openflare:{exec}:history`、`openflare:{exec}:task:<task_id>`、`openflare:{exec}:results:<task_id>`），兼容 Redis Standalone / Sentinel / Cluster。

写入先写任务元数据与各节点结果 Hash，再通过单键 Lua 脚本 `LPUSH` + `LRANGE 20 -1` + `LTRIM 0 19` 并回收溢出任务的元数据与结果键，保证列表严格不超过 20 条且无孤儿键。节点回传结果通过单键 Lua 脚本原子校验 `HEXISTS` 并 `HSET` 对应 `client` 字段，多节点并发回报不会互相覆盖。

## Alternatives considered

**把开关放进公共配置让前端直接读**。省掉一个接口，但会向未登录访问者暴露"实例开放远程执行"这一事实。

**开关支持运行时热更新**。更灵活，但远程执行是安全边界，运行期变化会让"当前是否可用"依赖读配置的时刻；启动快照 + 重启生效让语义唯一。

**执行历史保留在关系库，加保留期清理**。能长期留存与查询，但需要迁移、索引、清理任务与双库测试，而实际需求只是"最近执行过什么"；Redis + 20 条上限把成本降到一次 Lua 脚本。

**历史存 Redis 但不设上限**。会无限增长并最终拖垮 Redis；`LTRIM 0 19` 是显式的产品决定——**执行历史只有 20 条**。

## Consequences

收益：未登录访问者无法探测远程执行是否开放；开关的可用性在启动时确定，不随配置读取时机变化；执行历史从两张表 + 清理任务降为几个 Redis 键。

代价：开关变更必须重启，无法"临时打开一次"；执行历史只有 20 条且不持久化，Redis 重启即丢失（这是刻意的取舍）；`{exec}` Hash Tag 让所有执行键落在同一 slot，集群下这意味着执行历史不能水平分片。

已知边界：`demo_mode` 下即使 `enable_webshell` 为真也不可用，两个开关的交互需要在界面文案里同时说明。
