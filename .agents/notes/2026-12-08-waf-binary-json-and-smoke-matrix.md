# 2026-12-08 Edge WAF 二进制上传防误报、超大 JSON 前缀闭合及冒烟矩阵拆分

## 问题与架构归因

1. **二进制请求体触发 CRS 920270 误报（`attack.rs` / `waf.rs`）**
   - `zentinel-modsec` 仅对 `application/json`、`text/xml` / `application/xml` 及 `multipart/form-data` 使用专用解析器；其余 `Content-Type`（包含 `application/octet-stream` 或缺失 `Content-Type`）都会回落至 `parse_form_body()` 按 `application/x-www-form-urlencoded` 解析并检查 `920270`（非法字节/控制字符），导致原始二进制上传被 `403` 误拦。
   - **架构修复**：在 `attack.rs` 提取唯一媒体类型与二进制嗅探逻辑（`single_media_type`、`skips_body_for_content_type`、`has_no_content_type`、`is_binary_bytes`），在 `waf.rs` 的 `precheck` 与 `attack.rs` 均遵循同一规则——显式二进制媒体类型（非 `+xml`/`+json` 的音视频、图片、字体、`octet-stream`、`pdf`/`zip`/`gzip`/`zstd`、`grpc*`/`protobuf`/`msgpack`/`cbor`/`wasm` 等）跳过 `NeedsBody` 缓冲与 `tx.append_request_body`；未声明 `Content-Type` 且解压后前缀含控制符或非法 UTF-8 字节序列的请求（容忍 `64 KiB` 截断处的半截多字节 UTF-8 尾部）同样跳过请求体注入。Phase 1 与 Phase 2 头部、URI、查询、Cookie 与前置图节点规则不受任何影响。
2. **超大 JSON 截断导致 `ARGS` 规则漏检（`attack.rs`）**
   - 仅截取 `64 KiB` 前缀直接交给 `zentinel-modsec` 时，`serde_json::from_slice` 因缺少闭合引号/括号而返回 EOF，导致 `ARGS_POST` 为空，进而使针对 JSON 参数值匹配的 CRS `934180`/`942100` 在超长填充载荷下失效。
   - **修复**：引入 `is_json_content_type` 与 `repair_truncated_json`，仅当 `serde_json::from_slice::<IgnoredAny>` 返回 `err.is_eof()` 时对合法 UTF-8 前缀执行线性扫描闭合，安全补全未关闭的字符串值、丢弃半截键名或挂起键，并按容器栈补全 `}` / `]`，使前 `64 KiB` 字段能够进入 ModSecurity `ARGS` 变量参与完整匹配。
3. **测试架构拆分与增强**
   - 原 `components/edge/tests/runtime_smoke.py` 单文件达 3,552 行且与测试矩阵、区域组网用例耦合过重。
   - 拆分为：`smoke_harness.py`（公共控制器、`SmokeHTTPServer` 并发队列加固、`SmokeEdge`、WebSocket/TLS/H1 夹具）、`regional_smoke.py`（`regional` 拓扑/Mesh 套件与 CLI 分发）、`request_body_matrix.py`（独立可运行且内嵌于全量冒烟的多场景请求体状态码与内容完整性矩阵）以及精简后的 `runtime_smoke.py`（阶段化主流程并保留 `offline_tls.py`/`snapshot_disk_pressure.py` 所需重导出兼容层）。
   - 同时将 `components/edge/src/proxy/request.rs` 的 `filter_request_body` 收敛为清晰入口，并补全 Rust `tokio::io::duplex` 状态机单测、`request_preview.rs` 单元测试与 `components/tunnel/flared/src/ingress.rs` 请求体上限状态码测试。
