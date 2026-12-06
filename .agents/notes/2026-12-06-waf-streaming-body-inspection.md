# 2026-12-06 Edge WAF 请求体有界流式检测改造

## 问题根因

`v4.3.2` / `edge-v1.2.2`（提交 `124aae56`）在修复“分块传输或无 `Content-Length` 请求绕过 WAF 请求体检测”时，在 `ProxyService::handle_request` 前的 `build_request_context` 阶段无条件开启 `enable_retry_buffering()` 并预读全部请求体，超过 `MAX_INSPECTED_BODY_BYTES`（`64 KiB`）即返回 `HTTP 413`。

由于 Pingora 的 `FixedBuffer` 硬编码 `BODY_BUF_LIMIT = 64 * 1024`（见 `pingora-core` `v1/common.rs` 与 `v2/server.rs`），超出即清空并标记 `truncated`，原同步预读方案无法在不丢失数据的情况下放行大请求，进而误伤启用了全局或绑定 WAF 攻击防护规则的 AI 网关（`/v1/chat/completions` 等长上下文 JSON 请求体极易超过 64 KiB）、表单及上传业务；此外纯 `observe` 规则组和前置节点已短路的图也会触发误拒，且 413 绕过了 `WafAudit` 记录。

## 修复设计

1. **两阶段 DAG 预检（`attack.rs` + `waf.rs`）**：
   - `Engine::can_block` 标记规则组是否包含非 `observe` 规则，`Detector::inspect_headers` 仅运行 Phase 1（请求行、请求头、Cookie、CSRF/协议规则）。
   - `CompiledWaf::precheck` 按图拓扑求值：命中请求白名单、前置分支直达 `allow`/`block`/`pow`、或拦截型攻击节点在 Phase 1 已阻断时直接给出确定结论；仅当到达需要体检测的节点时返回 `WafPrecheck::NeedsBody`（纯 `observe` 节点继续评估后续分支/规则组，绝不拦截大请求）。
2. **有界流式检测（`proxy/{mod,request,responses}.rs`）**：
   - `Content-Length <= 64 KiB` 或本地 Pages 路由在 `request_filter` 同步读取并检测；
   - `Content-Length > 64 KiB`、`Transfer-Encoding: chunked` 及 HTTP/2 无长度头请求进入 `request_body_filter` 延迟检测：先校验整站/Compute `request_limit`（64 MiB / 1 MiB），再通过 `Some(Bytes::new())` 暂存分片直至收满 `64 KiB` 或流结束（首包即满足时零拷贝直出），在首个请求体字节送往源站前完成 `execute`，放行后将全部已缓冲字节与后续分片完整流式转发至源站。
   - 延迟拦截通过 `DeferredWafResponse` 在 `respond_to_failure` 输出自定义 `Block` 状态码/响应体或 `Takeover` PoW，并将 `error_while_proxy` 对 `HTTPStatus` 与延迟 WAF 响应禁用重试。
   - **关键兼容性细节**：Pingora `proxy_h2.rs` 的 `bidirection_down_to_up` 仅在 `e.esource == ErrorSource::Downstream` 时中止请求并返回错误（否则记录警告并吞错），因此 `request_body_filter` 返回的 WAF 拦截与 413 错误均须调用 `.into_down()`。

## 验证结论

- `cargo test --manifest-path components/edge/Cargo.toml`：72 项单元测试全部通过（含 `can_block`、Phase 1 头检测、截断 JSON 前缀防误报、前缀攻击拦截及 DAG `precheck` 短路测试）。
- `cargo clippy --manifest-path components/edge/Cargo.toml --all-targets`：本次改动文件零新增警告。
- `TMPDIR=/tmp python3 components/edge/tests/runtime_smoke.py components/edge/target/debug/openflare-edge`：完整通过，覆盖 > 128 KiB 请求体在 H1/Chunked/H2 及 `strict`/`observe` 路由下的 200 完整回显、小 Chunked 与 > 64 KiB 前缀攻击载荷 403 拦截及截断审计日志验证。
