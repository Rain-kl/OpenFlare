# Agent Note: HTTP/2 响应流控停滞只终止所属 stream

Status: implemented

## Problem

Pingora Core 0.9.1 的下游 HTTP/2 响应写入已经支持超时，但 Edge 没有为单个 H2 stream 配置它。客户端停止读取较大的响应时，代理可能一直等待窗口额度，影响当前请求的生命周期。此前贡献把整个 Pingora Core vendored 进来，以实现写超时和读超时；上游维护者要求优先复用发布版的已有写超时，避免贡献巨大的第三方源码树。

## Decision

继续使用 crates.io 的 Pingora Core 0.9.1，不在本贡献里维护源码副本。只对 HTTP/2 下游请求设置 60 秒的 `ServerSession::set_write_timeout`，该超时覆盖整个写调用，获得部分窗口额度不会重置外层计时。Edge 把本地策略响应和 Pages 静态文件分成最多 16 KiB 的块，每次写入单独计时。单块耗时超过 60 秒仍会中止，按每次流控进展重置计时需要 Pingora 支持。Pages 的 OFPD 数据块仍保留独立的 15 秒外层时限。HTTP/1.1 写入和上传读取不受本次调整影响。

直接写本地响应时，Pingora 外层超时返回的 `WriteTimedout` 未标明来源。Edge 将它归为下游错误，WAF 拦截页也向上传递写入失败。`FailToProxy.can_reuse_downstream` 保持为 `false`。在请求过滤阶段出错时，设为 `true` 会让 Pingora 调用 `finish()`，给未写完的响应发送正常的 `END_STREAM`。丢弃未完成的 H2 会话会取消当前流，底层连接由独立的接收循环管理。

测试以真实 Edge、TLS 和 HTTP/2 客户端复现：大型响应阻塞客户端 flow-control 窗口时，同一个 TCP 连接上的 GET 请求仍完成；缓慢上传每隔 13 秒继续发送 DATA 并完成；过期的响应 stream 收到 CANCEL，随后新的 GET 仍复用原连接。独立测试客户端只信任临时签发的 SAN 证书，没有跳过 TLS 证书校验。

## Alternatives considered

**修改并 vendored 整份 Pingora Core**：能同时补上请求正文读超时，但引入独立维护的第三方源码和协议分叉，与当前目标中的最小贡献相冲突。

**响应流控超时后关闭整个 TCP 连接**：实施简单，但同一连接的并发 HTTP/2 请求、缓慢但持续有进展的上传与重用行为都会被破坏。

**只调连接级 idle timeout**：无法区分正在完成的 sibling stream 与已停止消费的单独响应，也无法证明多路复用隔离。

## Consequences

收益：只修改 Edge 请求与失败响应处理，无 vendored 依赖树；输出停滞的 HTTP/2 stream 有有界等待，其他 stream 与已有连接可继续使用。

限制与后续调整：默认构建直接使用发布版 Pingora 0.9.1 的公开接口，分两处补上无上游兜底的 HTTP/2 读期限：
1. TLS 协商出 H2 或启用明文 h2c 时，Edge 在连接读取层（`h2_preface.rs`）为协议前言和首个 SETTINGS 帧共用 60 秒时限。收到完整帧（或 h2c 识别为 HTTP/1.x）后移除计时器，帧校验、请求接收和连接关闭仍由 Pingora 和 h2 处理。相比自建 H2 接收循环，这样保留原有流控限制与优雅停机逻辑，代价是转发底层连接的 I/O 与元数据 trait。
2. 回源前的 WAF 正文检查与站点认证登录 POST 通过 `prebuffer::Upload` 施加独立的 60 秒空闲期限，先轮询底层读取再检查到期，避免误杀已就绪的非空数据或 EOF；到期后收到空 DATA 帧或仍在等待时返回下游 `ReadTimedout`，并仅对 HTTP/2 映射为 408。

**故意未合入回源阶段全量 H2 上传包装（留作独立分支 `fix/pr-90-h2-read-deadlines`）**：在 Pingora 0.9.1 下把所有含正文的 H2 请求包装成 `ServerSession::Custom` 会丢失 `watch_h2_stream_close()`（`write_timeout: 0` 的 H2 上游在客户端 `RST_STREAM` 后可能挂死）、使重试退化为 `AuthorityPolicy::Custom`（被迫镜像 Pingora 私有 `reconcile_upstream_authority`），并把客户端慢上传与源站 `read_timeout` 耦合。该路径待上游 Pingora 在原生 `ServerSession::H2::read_body_bytes()` 提供 `read_timeout` 后再解决，或仅在确有 `read_timeout: 0` 慢上传攻击时作为临时缓解评估。

## Verification

使用 Linux x86-64 本地 Edge Debug 编译与独立 Go `net/http` HTTP/2 wire 客户端验证，输出 `ALL_HTTP2_FLOW_CONTROL_ISOLATION_GATES_PASS`。使用 Go HTTP2Config.CountError 记录接收 CANCEL 的实际时刻，约 60 秒。并发 GET、渐进 POST、耗时超过 60 秒的 32 MiB 下载和复位后的 GET 都在同一连接完成。测试不代表 Docker、ARM64 发布包或公网/NAT 测试完成。

以上验证记录来自原 PR。合并后对本地写入和错误收尾路径的调整仅做了静态审查。

2026-12-30 在 macOS arm64 上验证默认构建（仅含前言 60 秒期限、回源前 WAF/登录预读 60 秒期限及 H2 下游 `ReadTimedout`→408，不含回源阶段 B2 包装）：`make ai-guidance-check`、`gofmt`、`go vet` 通过；`cargo test --locked` 180 项通过（跳过 macOS `/var` 符号链接路径差异导致的无关测试 `offline_tls::tests::retained_tls_bundle_follows_persisted_previous_snapshot`）；`OPENFLARE_H2_READ_DEADLINES=1` 下空前言与不完整 `SETTINGS` 按时关闭，0B/1B 停滞登录 POST 分别在 `1m0.008s` / `1m0.009s` 返回 408 并复用原连接；标准 `http2_write_timeout.py` 在 `1m0.029s` 收到 `CANCEL` 并输出 `ALL_HTTP2_FLOW_CONTROL_ISOLATION_GATES_PASS`。

## 参与模型及分工

GPT-6：据上游维护者复审意见核对原生 Pingora 0.9.1、收窄实现、编写独立协议级回归并验证。原有 HTTP/3 原生接入与策略架构由项目原贡献者确定，见 Git 历史。
