# Agent Note: 保守默认共享缓存安全模型与策略版本隔离

Status: implemented

## Problem

上一版标准静态缓存尝试通过「先移除 Cookie 匿名探测回源、失败后带 Cookie 重试」和 `Vary: Cookie` 本机分区来兼容未声明缓存头的静态资源，但存在四类结构性问题：

1. **匿名回源不能证明跨用户可共享**：匿名请求仍携带访客 IP、地域、Referer 和查询参数；源站仅按 IP/地域鉴权或无 `public`/`s-maxage` 声明时，默认 2 小时 TTL 会误把受限响应当成公共副本分发。
2. **双次回源放大**：匿名探测遇到会话差异响应后必须再次携带原 Cookie 回源，并在 `CacheLock` 下容易放大源站压力。
3. **Vary 维度无界且权限变更无法失效旧缓存**：`User-Agent` 或未知 `Vary` 头会造成缓存碎片或漏隔离；WAF 规则、IP 组、站点认证变更没有绑定进 HTTP 缓存键版本，导致旧副本继续复用。
4. **缺少业务语义化的共享范围**：站点无法明确声明「哪些目录确实公开（去 Cookie 回源 + 默认 TTL）」、「哪些路径必须排除」或「哪些同内容资源由边缘 WAF / 站点认证保护」。

## Decision

将边缘缓存收敛为五个顺序阶段：**① 边缘访问权限检查（WAF / Site Auth / Basic Auth）→ ② 缓存资格与排除规则判断 → ③ 策略版本化缓存键构造（本机 + Mesh）→ ④ 单次回源（无匿名探测重试）→ ⑤ 响应安全检查**。

相关旧设计见 [反向代理 HTTP 缓存语义与分布式失效](2026-12-01-http-cache-semantics.md)；本篇取代其中「标准静态资源匿名探测与 `Vary: Cookie` 本机缓存」决定。

### 共享范围（`cache_share_scope`）

- **`origin_explicit`（默认）**：保守策略。保留原 Cookie 单次回源；仅当源站返回 `200`、MIME 匹配、显式声明 `Cache-Control: public` 或 `s-maxage`、且无 `Set-Cookie`/`private`/`no-store`/`Vary: Cookie`/不支持的 `Vary` 时才写入共享副本。未声明缓存头、仅 `max-age` 或仅 `Expires` 一律返回 `shared_cache_not_declared` 不入库。
- **`public_paths`**：管理员显式确认公开的路径前缀（`cache_public_paths`）。仅这些前缀在回源前移除 `Cookie`，即使源站未设置缓存头也应用分类默认 TTL（内容哈希资源 7 天、字体 24 小时、JS/CSS/图片/WebAssembly 等 2 小时）。`private`/`no-store`/`Set-Cookie`/MIME 不符仍然拒绝缓存。
- **`edge_protected`**：由边缘 WAF、Site Auth 或 Basic Auth 保护的同内容共享资源。鉴权仍在缓存查读前完成（覆盖本机、邻居、Range），关闭所有陈旧响应复用（`SWR=0`、`SIE=0`、`should_serve_stale=false`），权限检查每次执行。

`cache_exclude_paths` 优先级高于共享范围与默认策略，同时跳过读写并返回 `cache_excluded`（校验原始与百分号解码路径，拒绝 `.`/`..` 与反斜杠）。

### Vary 白名单、严格 MIME 与失效收紧

请求侧区分网页资源与可能个性化的下载内容。响应侧补全下载格式的 MIME 校验，仍保留默认静态策略对带业务 Cookie 下载请求的限制，防止增加格式支持时顺带放宽共享权限。

- 仅允许 `Accept-Encoding`、`Accept`、`Accept-Language`、`Origin`、`Referer` 参与 `Vary`；`Vary: Cookie` → `vary_cookie`，`Vary: X-Real-IP`/`X-Forwarded-For` → `vary_client_ip`，`Vary: *` 或非 UTF-8 → `vary_all`，其他未知/高基数字段（含 `User-Agent`/`Authorization`）→ `vary_unsupported`，一律不写入共享缓存。
- 已知静态扩展名与 `Content-Type` 不匹配时返回 `content_type_mismatch`；标准策略下的其他扩展名同时拒绝空类型、`text/html`、`application/xhtml+xml`、`application/json`、`application/octet-stream`。
- `401`/`403` 或携带 `WWW-Authenticate` 的响应返回 `origin_auth_required`，不返回陈旧副本，并在存在旧缓存元数据时立即触发本机与邻居失效。
- `should_serve_stale` 拒绝 `edge_protected`、非上游错误以及 4xx 响应。

### 策略版本与能力协商

- 旧版 v4 的全局访问策略摘要已由[内容版本和失效规则](../bug-fix/2026-12-31-edge-cache-invalidation.md)取代。
- 控制面通过 `site-cache-scope-v1` 能力门控新字段：仅当启用路由配置了非默认 `cache_share_scope`、非空 `cache_public_paths` 或非空 `cache_exclude_paths` 时声明该能力。

### 未缓存原因码扩展

Edge、`agent/observability.go` 白名单和三语控制台词典同步新增：`shared_cache_not_declared`、`origin_auth_required`、`sensitive_cookie`、`vary_cookie`、`vary_client_ip`、`vary_unsupported`、`content_type_mismatch`、`cache_excluded`、`access_policy_changed`、`signed_resource`。

## Alternatives considered

**继续扩大 Cookie / Referer / IP 缓存键维度**。无法解决源站未声明的访问权限问题，反而成倍增加变体并降低命中率；改为先鉴权后共享并收紧默认共享资格。

**默认严格禁止带 Cookie 首访写入公共副本**。虽然更保守，但会导致已登录站点上明确返回 `public, max-age=31536000, immutable` 的静态资源（如 `/_next/static/chunks/*.js`）在首访为登录态时反复无法预热；在保留 `public`/`s-maxage` 语义校验与无匿名探测的前提下允许其写入共享副本，兼顾安全与开箱命中率。

**继续使用匿名探测 + 二次 Cookie 重试**。会增加双次回源、放大并发压力，且匿名请求仍携带访客 IP/地域/Referer，不能证明其他访客有权访问。

按未缓存原因推断回源会把本地拒绝和缓存锁失败混入回源。使用下行字节估算上游流量还会把 304 复用的缓存正文算入源站带宽。Edge 直接记录上游请求标记和响应正文大小，旧日志不推算。

## Consequences

**收益**：消除了匿名探测双次回源与未声明资源跨用户泄漏风险；访问权限在每次读取前检查；管理员可通过控制台显式配置公开目录与排除规则，在安全前提下恢复无缓存头静态资源的高命中率。

**代价**：默认 `origin_explicit` 模式下，未设置 `public` 或 `s-maxage` 的源站静态资源不再自动跨用户共享，需源站补齐共享缓存头或在控制台配置 `public_paths`。

**验证**：Go 迁移/配置/接口/观测单测、Rust Edge 单元测试与 Python 冒烟测试覆盖显式 `public`/`s-maxage`、保守拒绝、公开目录默认 TTL、排除规则、受保护资源禁用陈旧响应与策略版本轮换、Vary 白名单、MIME 校验与 403 驱逐。

## Phase 2 follow-up: Review fixes, active edge cache purge, and cache analytics

- **安全与一致性修复**：
  - `components/edge/src/proxy/cache.rs` 新增 `normalize_match_path` 并在 `is_excluded` 同时校验原始、解码与规范化路径（拦截 `//`、`.`、`..` 与 `\`）；`path_matches` 对所有策略统一拒绝穿越段；放宽 `public_request_headers` 以兼容标准 Client Hints、W3C Trace Context 与常见代理/CDN 元数据头，同时继续拦截未知自定义凭据头；`edge_protected` 要求源站明确允许共享。业务 Cookie 可能改变上游内容，即使 Basic Auth 成功也跳过缓存。仅由 Edge 消费的站点认证 Cookie 不影响共享；扩展 `is_content_hashed_path` 支持 `_` 分隔与 12 位以上纯十六进制文件名。
  - `internal/openflare/edgeconfig/snapshot.go` 为 `site-cache-scope-v1` 增加 `route.Enabled` 守卫。
  - 控制台将 `PathListField`/`CacheHelpButton` 拆分为 `cache-path-list-field.tsx`，并在 `onBlur` 自动提交合法草稿、保留非法草稿并显示错误。
- **主动缓存清理（`site` / `prefix` / `url`）**：控制面 `POST /api/v1/d/proxy-routes/:id/cache/purge` 经 `internal/listener`（`EdgeCachePurgeRequested`）→ `internal/platform/bootstrap` → `internal/apps/openflare/websocket`（本地广播 + Redis `edge:cache_purge` 跨副本扇出）→ Edge WebSocket `cache_purge` 指令到达 `ofc::CachePurger`。`HttpStorage` 为每条路由维护原子 `route_generations` 并在 `Record` 记录 `route_id`/`target`，清理时同时删除匹配条目并推进资源与路由代次围栏，阻断清理前启动的在途回源写入。
- **缓存分析**：新增 `analytics.CacheAnalyticsReport`、`logstore.AccessLogStore.CacheAnalytics`（ClickHouse 与 GORM PG/SQLite 双实现）、`GET /api/v1/d/access-logs/cache-analytics` 与 `/cache-analytics` 页面，展示全站命中率、符合条件命中率、带宽命中率、本机/邻居命中占比、未缓存原因分布与重复回源资源排行。

## Phase 3 & review fixes: Persistent purge generation, accurate analytics, flexible cache key, and Edge signed URLs

- **审查缺陷修复**：
  - `CacheAnalytics` 按 `ExactHost` 精确筛选，排除 Pages 块缓存。只有实际回源后缺少共享声明或新鲜度的拒绝请求才补入可缓存分母。重验证计入回源请求，缓存提供的正文仍计入流量命中。三个日志后端均按日志时间和 ID 取最近一次回源的原因。
  - 主动清理的持久化序号、重连补偿和 Mesh 校验见[边缘缓存失效范围](../bug-fix/2026-12-31-edge-cache-invalidation.md)。
  - `url` 清理模式前后端统一拒绝 `#fragment` 并在控制面记录结构化清理审计日志；`PathListField` / `ChipListEditor` 在存在非法草稿时通过 `onDraftErrorChange` 阻断表单保存；关闭缓存时保留 `CachePurgeCard` 以便清理残留对象；补齐 `/cache-analytics` 全局搜索词条。
- **灵活缓存键（`site-cache-advanced-v1`）**：支持 `include_all`（默认）、`ignore_all`、`ignore_list`、`include_list`（支持 `prefix*` 通配符如 `utm_*`）及最多 8 项安全自定义 `extra_vary_headers`（前后端与 Edge 三端均拒绝 `cookie`/`authorization`/`proxy-authorization`/`x-real-ip`/`x-forwarded-for`/`forwarded`/`user-agent`/`*`）。
- **边缘签名 URL 验证（严格 Fail-Closed）**：在 `proxy/request.rs` 的 Stage 1 鉴权（`basic_auth` 之后、缓存查询之前）校验 HMAC-SHA256 签名（原文 `{path}\n{expires}`，开启 IP 绑定时追加 `\n{client_ip}`）、过期时间与允许时钟偏移；无效、过期、重复参数、IP 不匹配或路径穿越直接返回 `403` 并记录 `signed_resource`，永不读缓存或陈旧响应；校验通过后仅从缓存键剔除 `sign_param`/`expires_param`（不修改回源请求），同时禁用该请求的陈旧响应复用。控制台永远不回显 `secret` 明文（仅暴露 `has_secret`），禁用时自动清空。

签名配置和缓存策略共用存储字段。更新、展示及编译快照均拒绝损坏的配置，避免一次普通编辑把签名要求覆盖为空设置。查询参数名在验签与缓存计算时采用相同的单次解码规则。

轻量源站鉴权子请求与热点资源预热留待后续按需推进。
