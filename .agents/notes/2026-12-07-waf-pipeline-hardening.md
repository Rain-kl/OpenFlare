# 2026-12-07 Edge WAF 全链路安全与性能加固

## 背景与问题归因

继有界流式检测落地后，针对 `openflare-edge` 从收包（`request_filter` / `request_body_filter`）到策略判定、自定义错误响应以及回源构造（`upstream_peer` / `upstream_request_filter`）全链路的系统审查发现以下 10 类缺陷与隐患：

1. **Header 预检遗漏 Phase 2 URI/查询/Cookie 检测（高）**：`Detector::inspect_headers` 仅运行 Phase 1，而 OWASP CRS 大量 SQLi/XSS/RCE/LFI/SSTI 规则位于 Phase 2（同时检查 `REQUEST_URI`、`ARGS_GET`、`REQUEST_COOKIES`、`REQUEST_HEADERS`）。导致大请求体或分块传输进入 `defer_waf` 时提前建立回源连接并发送请求头，且需等到体流结束才拦截。由于当前 CRS 规则集不包含 `REQBODY_ERROR` 规则且 `zentinel-modsec` 对空体 JSON/XML/表单/Multipart 解析返回空成功，可在 `inspect_headers` 内直接执行空请求体 `process_request_body()`，确保所有 Phase 1 与 Phase 2 头/路径/参数/Cookie 规则在建连前拦截。
2. **多规则组 `precheck` 在首个 `NeedsBody` 早退（高）**：前序攻击防护组返回 `NeedsBody` 时立即结束 `evaluate`，导致排在后面的 IP/地域/UA 黑名单组在建连前未能求值。
3. **全局白名单路径遍历绕过（高）**：白名单仅比对原始 `uri.path()`，未拦截 `.`、`..`、反斜杠、`%00` 及百分号编码/双重编码变形。
4. **压缩请求体未解压直接送检（高）**：`zentinel-modsec` 不解压 `Content-Encoding` 请求体。
5. **IPv4-mapped IPv6 / IPv6 规范化缺失与热路径线性扫描（高）**：`::ffff:x.x.x.x` 与非压缩 IPv6 在 `ip_matches` 字符串等值比对与 GeoIP/PoW 中失效；且每请求线性遍历 `document.ip_groups` 并重复解析 CIDR。
6. **请求 Framing 与重试缓冲边界（中）**：`fits_retry_buffer` 未排除携带 `Transfer-Encoding` 的请求，且 `request_content_length` 只读首条 `Content-Length`，对多条冲突 `Content-Length` 未拒绝缓冲信任。
7. **`request_filter` 原地篡改 `session.req_header_mut()`（中）**：剥离 WebSocket 升级头与 `site_auth` Cookie 改变了共享下游请求头，破坏延迟 WAF 检测及 `WafAudit` 预览一致性。
8. **管线顺序与块响应规范（中）**：
   - `site_auth` 先于 WAF 会让封禁 IP 收到 303 登录跳转而非 403 WAF 审计；同时发现内部 PoW 端点 `/api/pass-challenge?id=...` 的 `id` 参数会触发 CRS `932350`（严格 RCE 规则），因此将 `serve_pow_api` / `serve_pow_static` 置于 WAF 前、WAF 置于 `site_auth` 前，并对登录表单 `POST /.openflare/site-auth` 延迟到 WAF 放行后再读取凭证体，兼顾入口安全与复杂密码防误报。
   - 自定义 HTML 拦截响应原调用 Pingora `respond_error_with_body`，缺少 `Content-Type: text/html; charset=utf-8` 并在 `HEAD` 请求输出响应体。
9. **预期延迟拦截触发错误日志刷屏（低）**：`fail_to_proxy` 先于 `suppress_error_log` 执行且取出 `deferred_waf_response`，导致 Pingora 记录无意义 `ERROR Fail to proxy`。
10. **延迟缓冲分片二次大拷贝（低）**：混合小缓冲与大块 `incoming` 时先将整块大帧并入 `pending.buffer`，即便被拦截也造成多余内存拷贝。

## 核心设计改动

- **IP 规范化与预编译集合**（`policy/mod.rs`、`policy/waf.rs`、`config.rs`、`geoip.rs`、`proxy/mod.rs`、`proxy/request.rs`、`policy/pow.rs`）：
  - 新增 `normalize_ip` / `parse_normalized_ip` / `IpCidr`，在接入层、`cf-connecting-ip`、GeoIP、`ip_in_cidr`、`pow_list_match` 统一展开 IPv4-mapped IPv6（含 `/96..=128` 映射 CIDR）与 IPv6 规范表示。
  - 在 `CompiledWaf` 内编译内联 `CompiledIpSet`（`HashSet<IpAddr>` + `Vec<IpCidr>`）与 `Arc<HashMap<u64, CompiledIpSet>>`，在 `AppliedConfig::merge_ip_groups` 与 `restore_snapshot_from_str` 同步刷新。
- **白名单遍历阻断与多组预检修复**（`policy/mod.rs`、`policy/waf.rs`、`policy/pow.rs`）：
  - 新增专用路径百分号解码器与安全校验 `is_safe_whitelist_path`（不将 `+` 视为空格，最多两轮百分号解码，拒绝 `.`/`..`/分号路径参数、`\` 与 `\0`），同时加固 WAF 白名单与 PoW `path_rules.whitelist`。
  - `CompiledWaf::evaluate` 遇到 `GraphOutcome::NeedsBody` 时记录 `needs_body = true` 并继续遍历后续规则组。
- **Phase 2 空体预检与有界请求体解压**（`policy/attack.rs`）：
  - `Detector::inspect_phase` 无条件调用 `tx.process_request_body()?`。
  - 新增 `decode_body_for_inspection` + `read_bounded`，对 `gzip`/`x-gzip`（使用 `MultiGzDecoder` 防拼接绕过）、`deflate`（zlib 优先回退 raw deflate）及 `zstd` 执行最多 2 层、严格上限 `64 KiB` 的解压检测；遇到截断流保留已解压前缀，遇到 0 字节输出（含伪造 `Content-Encoding` 的明文攻击载荷）自动保留上一层字节。
- **代理管线与响应语义收敛**（`proxy/{mod,request,responses,upstream}.rs`）：
  - `handle_request` 收敛为：`serve_pow_api`/`serve_pow_static` → WAF（豁免登录体）→ `pow_session` 刷新 → `site_auth` → `login` 限流与 `8 KiB` 表单读取 → 业务限流/鉴权/Pages。
  - 严格 `request_content_length`（拒绝冲突值）并禁止带 `Transfer-Encoding` 请求进入同步重试缓冲；`filter_request_body_waf` 仅截取前 `64 KiB` 检测并在拦截时不合并超大 `incoming` 分片。
  - 将 WebSocket `Upgrade`/`Connection` 与 `__Host-openflare_site_auth` Cookie 剥离移入 `upstream.rs`（`select_upstream` 与 `prepare_upstream_request`），保持 `session.req_header()` 只读不变。
  - 新增 `respond_waf_block` 设置 `Content-Type: text/html; charset=utf-8`、禁止 keep-alive 并遵守 `HEAD` 无体语义；在 `RequestLogContext` 记录 `waf_responded` 并实现 `ProxyHttp::suppress_error_log`。

## 验证结果

- `cargo test --manifest-path components/edge/Cargo.toml`：78 项单元测试全部通过（含全 17 类 Strict 空体 Phase 2 无误报验证、查询/Cookie Phase 2 预检拦截、gzip/x-gzip/deflate/zstd/拼接/多层/炸弹/截断/伪造头测试、IPv4-mapped IPv6 与 `sync_ip_groups` 测试、白名单遍历拒绝与多组预检短路的单元测试，以及冲突/多值 `Content-Length` 解析测试）。
- `cargo clippy --manifest-path components/edge/Cargo.toml --all-targets`：无新增警告。
- `TMPDIR=/tmp python3 components/edge/tests/runtime_smoke.py components/edge/target/debug/openflare-edge`：端到端冒烟完整通过（`Edge runtime smoke passed`）。
