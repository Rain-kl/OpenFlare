# Agent Note: WAF 请求体有界流式检测管线

Status: implemented

## Problem

`v4.3.2` 修"分块传输或无 `Content-Length` 请求绕过 WAF 请求体检测"时，在 `build_request_context` 阶段无条件开启 `enable_retry_buffering()` 并预读全部请求体，超过 64 KiB 即返回 413。Pingora 的 `FixedBuffer` 硬编码 `BODY_BUF_LIMIT = 64 * 1024`，超出即清空并标记 `truncated`，原方案无法在不丢数据的前提下放行大请求。

后果是启用 WAF 的 AI 网关（`/v1/chat/completions` 等长上下文 JSON 极易超 64 KiB）、表单与上传业务被误拒；纯 `observe` 规则组和前置节点已短路的图也会触发；413 还绕过了 `WafAudit` 记录。

## Decision

### 两阶段 DAG 预检

`Engine::can_block` 标记规则组是否含非 `observe` 规则；`Detector::inspect_headers` 只跑 Phase 1（请求行、请求头、Cookie、CSRF/协议规则）。`CompiledWaf::precheck` 按图拓扑求值：命中请求白名单、前置分支直达 `allow`/`block`/`pow`、或拦截型攻击节点在 Phase 1 已阻断时直接给出确定结论；仅当到达需要体检测的节点时返回 `NeedsBody`。纯 `observe` 节点继续评估后续分支，绝不拦截大请求。

Phase 1 之后**无条件调用 `process_request_body()`**（空体），让位于 Phase 2 的 URI/查询/Cookie/头规则在建连前完成判定——CRS 的 SQLi/XSS/RCE/LFI/SSTI 大量在 Phase 2。当前规则集不含 `REQBODY_ERROR` 规则，且 `zentinel-modsec` 对空体 JSON/XML/表单/Multipart 解析返回空成功，所以空体预检不会引入误报。

多规则组求值时，遇到 `NeedsBody` 只记 `needs_body = true` 并**继续遍历后续规则组**，避免排在后面的 IP/地域/UA 黑名单组在建连前未求值。

### 有界流式检测

`Content-Length ≤ 64 KiB` 或本地 Pages 路由在 `request_filter` 同步读取并检测。

`Content-Length > 64 KiB`、`Transfer-Encoding: chunked`、HTTP/2 无长度头请求进入 `request_body_filter` 延迟检测：先校验整站/Compute `request_limit`（64 MiB / 1 MiB），再通过 `Some(Bytes::new())` 暂存分片直到收满 64 KiB 或流结束（首包即满足时零拷贝直出），在首个请求体字节送往源站前完成 `execute`，放行后把已缓冲字节与后续分片完整流式转发。

延迟拦截通过 `DeferredWafResponse` 在 `respond_to_failure` 输出自定义 `Block` 状态码/响应体或 `Takeover` PoW，并对 `HTTPStatus` 与延迟 WAF 响应禁用重试。

**关键兼容性细节**：Pingora `proxy_h2.rs` 的 `bidirection_down_to_up` 只在 `e.esource == ErrorSource::Downstream` 时中止请求并返回错误（否则记警告并吞错），因此 `request_body_filter` 返回的 WAF 拦截与 413 都必须调用 `.into_down()`。

### 解压与编码

`zentinel-modsec` 不解压 `Content-Encoding` 请求体，必须在送入检测前解压：`gzip` / `x-gzip` 用 `MultiGzDecoder`（防拼接绕过）、`deflate`（zlib 优先回退 raw deflate）、`zstd` 与 `brotli`，最多 2 层、严格上限 64 KiB；截断流保留已解压前缀，0 字节输出（含伪造 `Content-Encoding` 的明文载荷）自动保留上一层字节。

### 截断修复

`zentinel-modsec` 从 v0.18.0 起在解析时记录已经读完的 JSON 值，后续遇到 EOF 仍保留这些参数，并标记正文解析错误（[上游修复 #193](https://github.com/zentinelproxy/zentinel-modsec/pull/193)）。Edge 固定使用 v0.20.0（默认 `SecParseXmlIntoArgs Off`，对齐 ModSecurity v3，XML 仅写入 `xml` 集合供 `XML:/*` 与 `XML://@*` 读取，不再写入 `args_post`），不再替完整字段补齐整个 JSON 文档。只有明确发生截断且末尾是未读完的字符串**值**时，才去掉残缺的 UTF-8 或转义尾部、补一个引号，让引擎看到已经读到的内容；半截键名原样交给引擎。修饰只作用于检测副本，代理转发不变，审计仍记录为部分检测。上游 XML 仍在元素闭合时才记录文本，继续使用 `repair_truncated_xml` 保留开元素中的文本。

本次依赖与适配更新由 OpenAI Dot 子代理核对上游、实现并验证。

### 二进制与无类型请求体

`zentinel-modsec` 只对 `application/json`、`text/xml` / `application/xml`、`multipart/form-data` 用专用解析器，其余（含 `application/octet-stream` 或缺失 `Content-Type`）回落 `parse_form_body()` 按 urlencoded 解析并检查 `920270`（非法字节），导致二进制上传被 403 误拦。

统一规则：显式二进制媒体类型（非 `+xml` / `+json` 的音视频、图片、字体、`octet-stream`、`pdf` / `zip` / `gzip` / `zstd`、`grpc*` / `protobuf` / `msgpack` / `cbor` / `wasm`）跳过 `NeedsBody` 缓冲与 `tx.append_request_body`；未声明 `Content-Type` 且解压后前缀含控制符或非法 UTF-8（容忍 64 KiB 截断处的半截多字节尾部）同样跳过体注入。Phase 1 / Phase 2 的头部、URI、查询、Cookie 与前置图节点规则不受影响。

### 管线顺序

`handle_request` 收敛为：`serve_pow_api` / `serve_pow_static` → WAF（豁免登录体）→ `pow_session` 刷新 → `site_auth` → `login` 限流与 8 KiB 表单读取 → 业务限流/鉴权/Pages。

`site_auth` 必须在 WAF 之后：否则封禁 IP 会收到 303 登录跳转而非 403 WAF 审计。内部 PoW 端点 `/api/pass-challenge?id=...` 的 `id` 参数会触发 CRS `932350`，所以 PoW 静态/API 必须在 WAF 之前。登录表单 `POST /.openflare/site-auth` 延迟到 WAF 放行后再读取凭证体，兼顾入口安全与复杂密码误报。

`request_filter` 不再原地篡改 `session.req_header_mut()`：剥离 WebSocket `Upgrade` / `Connection` 与 `__Host-openflare_site_auth` Cookie 移入 `upstream.rs`（`select_upstream` 与 `prepare_upstream_request`），保持 `session.req_header()` 只读，否则会破坏延迟 WAF 检测与 `WafAudit` 预览一致性。

### IP 匹配与准入

`normalize_ip` / `parse_normalized_ip` / `IpCidr` 在接入层、`cf-connecting-ip`、GeoIP、`ip_in_cidr`、`pow_list_match` 统一展开 IPv4-mapped IPv6（含 `/96..=128` 映射 CIDR）与 IPv6 规范表示。`CompiledIpSet`（`HashSet<IpAddr>` + 有序合并的 `Vec<IpCidr>`）在配置编译时构建，热路径只做一次二分定位，取代每请求线性遍历 `document.ip_groups`。

生产检测与影子检测共享物理线程池：生产优先出队，无法抢占已运行的影子作业，因此影子有效并发上限取配置值与"线程数减一"的较小值；仅一个线程时直接拒绝影子任务。这是线程占位约束，不提供操作系统级 CPU 或延迟保证。

检测任务的唯一终态由完成、取消、超时三者中先提交的一方决定，同一结果只交付一次，随后到达的取消或队列清理不改写它；唤醒异步调用者在释放任务状态锁之后执行。

### 响应语义

`respond_waf_block` 设置 `Content-Type: text/html; charset=utf-8`、禁止 keep-alive、遵守 `HEAD` 无体语义；`RequestLogContext` 记录 `waf_responded`，实现 `ProxyHttp::suppress_error_log`，避免预期延迟拦截刷 `ERROR Fail to proxy`。冲突或多值 `Content-Length` 拒绝进入同步重试缓冲；带 `Transfer-Encoding` 的请求也排除。

### 测试矩阵

`runtime_smoke.py` 曾膨胀到 3,552 行，拆为 `smoke_harness.py`（控制器、`SmokeHTTPServer`、`SmokeEdge`、WebSocket/TLS/H1 夹具）、`regional_smoke.py`（拓扑/Mesh 套件）、`request_body_matrix.py`（独立可运行的请求体状态码与内容完整性矩阵）与精简后的 `runtime_smoke.py`。

## Alternatives considered

**对所有请求一律预读全量正文再检测**。实现最简单，但 Pingora 的 64 KiB 缓冲是硬限制，大请求只能 413；这等于用可用性换覆盖率，且 413 绕过审计。

**完全交给上游解析前缀**。可以省去本地补全，但上游明确不采纳半截字符串，XML 元素仍须等到闭合才会提交文本。保留这些边界处理，完整 JSON 值则只由上游解析。

**把二进制请求体也按 urlencoded 解析**。会让所有图片/字体/压缩包上传触发 `920270`；显式媒体类型白名单 + 无类型请求体的字节嗅探是唯一能同时保住覆盖率与可用性的做法。

**在 `request_filter` 里改写共享请求头**。代码更集中，但 `session.req_header_mut()` 是下游共享状态，改写后延迟 WAF 检测读到的头与真实请求不一致，`WafAudit` 预览也会错位。

## Consequences

收益：128 KiB 以上请求体在 H1/Chunked/H2 与 `strict`/`observe` 路由下都能完整回显；小 Chunked 与 64 KiB 前缀攻击载荷仍返回 403 并落审计；AI 网关、表单与上传不再被误拒。

代价：管线顺序成为强约束（PoW → WAF → site_auth → 业务），任何一处顺序调整都会改变"谁先看到请求"；解压 + 截断修复 + 二进制嗅探三套逻辑都在热路径上，必须严格有界；延迟检测让"拦截时刻"晚于请求头到达源站，`upstream_peer` 之前的连接建立顺序需要持续关注。

验证：Edge 单测 78 项（17 类 Strict 空体 Phase 2 无误报、查询/Cookie Phase 2 预检、gzip/x-gzip/deflate/zstd/拼接/多层/炸弹/截断/伪造头、IPv4-mapped IPv6 与 `sync_ip_groups`、白名单遍历拒绝、多组预检短路、冲突/多值 `Content-Length`）+ Clippy 无新增警告 + 端到端冒烟。
