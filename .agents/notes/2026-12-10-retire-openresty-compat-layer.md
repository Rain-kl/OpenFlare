# 移除 OpenResty 历史兼容层与实现绑定命名重构

## 变更背景

v4.0.0 将边缘数据面从 OpenResty 切换至基于 Pingora 的 `openflare-edge` 后，系统内仍残留两类历史兼容包袱：
1. 运行时过渡兼容层：在线引擎迁移、`openflare-agent` 旧版发布检查与标签校验、`openresty_config` 快照别名、`repeatLegacyApplyLog`、退役参数拦截 `IsRetiredEdgeOption` 及过渡期文档/文案。
2. 绑定具体组件名的契约与存储命名：`of_nodes` 表列及 `NodePayload`/控制面 API/自动化契约/前端类型中的 `openresty_status`、`openresty_message`、`openresty_connections`、`restart_openresty_requested`。

## 决策与原则

- 确立契约命名硬性约束并写入 `AGENTS.md`：数据库字段、配置键与外部接口契约禁止绑死具体底层实现组件名（如 `openresty_*`、`pingora_*`），改用领域语义抽象命名：
  - `openresty_status` → `edge_status`
  - `openresty_message` → `edge_message`
  - `openresty_connections` → `edge_connections`
  - `restart_openresty_requested` → `restart_edge_requested`
- 移除全部 OpenResty 过渡分支（包括在线 `openresty` → `pingora` 迁移、`openflare-agent` GitHub Release 回退、`openresty_config` 解码别名、`repeatLegacyApplyLog`、`of_config_versions.source_version`/`main_config`/`rendered_config` 与 `SiteReleaseSource`、`IsRetiredEdgeOption`）。
- `/api/v1/d/option/*` 改用正向白名单校验已知选项键，防止任意退役或无效键静默写入 `w_system_configs`。
- 新增双库 Goose 迁移（DDL 与 DML 分文件）：重命名 `of_nodes` 运行状态列、清理废弃 `of_config_versions` 字段与旧记录，并将 `of_apply_logs.engine` 默认值更新为 `'pingora'`。
