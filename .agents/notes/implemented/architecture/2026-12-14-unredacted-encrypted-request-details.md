# Agent Note: 请求详情全量无脱敏保留与独立表静态加密存储

Status: implemented

## Problem

1. 既有 [保留历史的日志升级](./2026-12-12-log-history.md) 针对 `access_detail_scope=security_v1` 实施了严格的白名单投影与值隐去策略：Edge `request_preview.rs` 与主控 `RequestProjection.Canonical()` 仅保留 `content-length`、`content-type` 等少数请求头和 JSON/表单中 7 个分页字段，其余请求头（`origin`、`user-agent`、`cookie`、`authorization`、`referer` 等）与几乎所有攻击载荷正文均被隐去（显示「内容已隐去」），导致开启采集后仍无法排查 WAF 拦截与误报依据。
2. 既有的 `of_request_details.detail_json` 以明文存储且三库约束上限仅 `24576` 字节，既不足以容纳完整请求头、查询参数与高达 64 KiB 的请求体，也不适合直接存放未经脱敏的敏感凭据（`Cookie`、`Authorization`、密码载荷等）。
3. 控制台「请求」页签直接平铺所有请求头与请求体且未限制高度，字段较多或正文较长时会大幅拉长内嵌详情行并挤压日志工作台可视空间。

## Decision

1. **移除 Edge 与主控的请求内容隐去及字段过滤**：
   - Edge `components/edge/src/proxy/request_preview.rs` 不再对请求头或请求体做字段白名单、单头 `1024` 字节限制与 `[REDACTED]` 过滤；同步采集 `query`（上限 16 KiB）、完整请求头（上限 128 项 / 24 KiB）以及已观察到的完整请求体（上限 64 KiB，对齐 WAF 预读缓冲）。有效 UTF-8 载荷按原文保留，包含非 UTF-8 字节或压缩二进制数据时标记 `body_encoding="base64"` 无损编码；若超出传输或代理预算则保留前缀并设置 `body_truncated=true` / `headers_truncated=true` / `query_truncated=true`。
   - Edge 心跳附件数组上限 `MAX_UPLOAD_BYTES` 与主控 `protocol/request_details.go` `maxDetailUpload` 同步升至 `512 KiB`；`RequestProjection.Canonical()` 使用关闭 HTML 转义的 `json.Encoder`（`SetEscapeHTML(false)`）编码并将明文 JSON 上限设为 `96,000` 字节，避免 `<`、`>`、`&` 膨胀导致合法载荷被误拒。
2. **独立表扩容与主控侧 AES-256-GCM 静态加密**：
   - 新增三库 Goose 迁移 `202612140006_expand_request_details.sql`，将 `of_request_details.detail_json` 的 `CHECK` 上限由 `24576` 扩容至 `131072`（128 KiB）。SQLite 因不支持直接 `ALTER CONSTRAINT`，采用标准的临时表 `of_request_details_new` 重建并迁移既有行。
   - 在 `internal/repository/logstore/request_detail.go` 中为 SQLite、PostgreSQL 与 ClickHouse 共用的 `BatchInsertRequestDetails` 与 `openDetail` 接入 AES-256-GCM 静态加密（`enc:v1:` 前缀）。密钥由主控 `config.Config.App.SessionSecret` 经域隔离哈希 `SHA-256("openflare:request_detail:v1:" + secret)` 派生，绝不下发至边缘节点；加密 AAD 绑定 `access_log_id|logged_at_unix_us|request_id|node_id|site_route_id|site_release_sequence|site_payload_checksum`，防止密文跨行或跨站点篡改。缺少密钥时拒绝读写，读路径兼容校验升级前尚在 TTL 内的旧版明文 JSON 行。
3. **控制台「请求」页签限高滚动与交互**：
   - `frontend/app/(main)/access-logs/components/request-inspector.tsx` 为查询参数（`max-h-24`）、请求头（`max-h-72`）与请求体（`max-h-72`）分别提供独立 `overflow-y-auto overscroll-contain` 虚线边框滚动区域，并在 `body_encoding === 'base64'` 时提供原 Base64 与 UTF-8 文本预览一键切换；同步更新三语 i18n 文案与旧版元数据兼容条目。

## Alternatives considered

- **在 Edge 节点本地执行加密**：需要在不可信/公网 PoP 节点分发或派生解密密钥，一旦节点失陷会扩大历史库内敏感数据的暴露面；改为仅在主控写入 `of_request_details` 时加密、边缘仅保留最多 30 秒易失内存缓冲且不落盘，边界更清晰。
- **保留 24 KiB 列约束并通过截断兼容加密膨胀**：Base64 与 AES-GCM 开销会把明文可用空间压缩到约 18 KiB，无法完整保存 64 KiB WAF 探测窗口内的载荷；扩展至 128 KiB 可无损覆盖 64 KiB 正文与 24 KiB 请求头。
- **将 `of_request_details` 纳入 `rotate-credentials` 主库旋转事务**：`of_request_details` 可独立切换至不支持单行事务更新的 ClickHouse MergeTree 且天然为 1–30 天短期表，未强制将其绑定到主库凭证轮换命令。

## Consequences

- `of_request_details.detail_json` 在所有日志后端中均以密文落盘，但前提是生产配置了有效的 `APP_SESSION_SECRET`；若日后轮换 `APP_SESSION_SECRET`，轮换前留存的短期请求详情在过期前将因解密失败返回不可用（404），不影响主库凭证与其余访问日志。
- 请求头阶段已命中拦截的请求仍保持仅复用已观察数据（不额外从客户端阻塞读取正文，维持抗慢速攻击边界），此时正文状态仍为 `not_observed`。
- 取代 [保留历史的日志升级](./2026-12-12-log-history.md) 中关于请求详情字段白名单脱敏与 24 KiB 投影预算的旧决策，后续演进以本笔记与 [observability-design](../../../../docs/design/observability-design.md) 为准。

## Verification

- Rust Edge 单元测试覆盖 `request_preview`、`detail` 与 `access_log`（查询参数、重复与超长请求头、任意媒体类型正文、Base64 二进制、超限截断预算控制）。
- Go 测试覆盖 `internal/openflare/protocol`、`internal/repository/logstore`（含 `detail_json` 密文落盘、错误密钥与 AAD 篡改拒绝）、`internal/apps/openflare/observability`、`internal/apps/openflare/agent`、`internal/apps/openflare/logwriter` 与 `internal/infra/persistence/migrator`（含 SQLite `202612140006` 迁移保数据与 Up-Down-Up）。
- 前端校验覆盖 `vitest`（`request-workbench.test.tsx`）、`check:i18n`、`tsc` 与 `eslint`。
