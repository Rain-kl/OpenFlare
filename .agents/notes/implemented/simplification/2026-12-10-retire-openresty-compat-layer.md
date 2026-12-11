# Agent Note: 移除 OpenResty 兼容层与实现绑定命名

Status: implemented

## Problem

v4.0.0 把边缘数据面从 OpenResty 切到基于 Pingora 的 `openflare-edge`，但系统里留下两类包袱：

**运行时过渡层**：在线引擎迁移、`openflare-agent` 旧版发布检查与标签校验、`openresty_config` 快照别名、`repeatLegacyApplyLog`、退役参数拦截 `IsRetiredEdgeOption`，以及一批"过渡期"文档与文案。

**绑死实现的契约命名**：`of_nodes` 表列与 `NodePayload` / 控制面 API / 自动化契约 / 前端类型中的 `openresty_status`、`openresty_message`、`openresty_connections`、`restart_openresty_requested`。

第二类问题比第一类更持久：字段名一旦进入数据库、API 契约与自动化工具，就再也无法在替换底层组件时自然消失。

## Decision

**契约命名硬性约束写进 AGENTS.md**：数据库字段、配置键与外部接口契约禁止绑死具体底层实现组件名（如 `openresty_*`、`pingora_*`），统一改用领域语义抽象命名——`openresty_status` → `edge_status`、`openresty_message` → `edge_message`、`openresty_connections` → `edge_connections`、`restart_openresty_requested` → `restart_edge_requested`。

**移除全部 OpenResty 过渡分支**：在线 `openresty` → `pingora` 迁移、`openflare-agent` GitHub Release 回退、`openresty_config` 解码别名、`repeatLegacyApplyLog`、`of_config_versions.source_version` / `main_config` / `rendered_config` 与 `SiteReleaseSource`、`IsRetiredEdgeOption`。

**`/api/v1/d/option/*` 改用正向白名单**校验已知选项键，防止任意退役或无效键静默写入 `w_system_configs`。

**双库 Goose 迁移（DDL 与 DML 分文件）**：重命名 `of_nodes` 运行状态列、清理废弃 `of_config_versions` 字段与旧记录、把 `of_apply_logs.engine` 默认值更新为 `'pingora'`。

## Alternatives considered

**保留 `openresty_*` 字段名，只在 UI 上显示为"边缘状态"**。改动最小，但契约里会永久留下一层误导：任何读 API 的人都会以为底层还是 OpenResty，且下一次替换组件时同样的问题会重演。

**保留兼容别名读旧字段**。能让混合版本平滑过渡，但 v4.0.0 已发布足够久，继续保留只会让"哪个名字是权威"长期模糊；迁移直接改名。

**只改前端类型，不改数据库列**。会造成三层命名不一致，比全改更糟。

## Consequences

收益：契约不再绑死实现组件名，后续替换数据面无需再改字段；退役参数被白名单拦住后不会静默写入配置；过渡期分支删除后，配置版本与发布日志只有一条路径。

代价：一次涉及数据库列、API 契约、自动化工具与前端类型的跨层重命名，任何一处遗漏都会导致该字段在某个通道读不到值；`of_apply_logs.engine` 的默认值变更会影响历史记录的解读。

已知边界：这是一次**破坏性契约变更**，外部自动化脚本如果直接读旧字段名会失效——这属于刻意的取舍，不是疏漏。
