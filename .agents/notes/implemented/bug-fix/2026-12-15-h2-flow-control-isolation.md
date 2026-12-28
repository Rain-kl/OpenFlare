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

后续调整：默认构建直接使用发布版 Pingora 的公开接口。TLS 协商出 H2 或启用明文 h2c 时，Edge 在连接读取层为协议前言和首个 SETTINGS 帧共用 60 秒时限。收到完整帧后移除计时器，帧校验、请求接收和连接关闭仍由 Pingora 和 h2 处理。相比自建 H2 接收循环，这样能保留原有的流数量限制和优雅停机逻辑，代价是需要转发底层连接的 I/O 和元数据接口。

请求正文读取复用现有会话适配器，WAF 和登录请求的预读也使用同一计时逻辑。读取被取消或收到空 DATA 时保留原截止时间，收到非空数据后才重新计时。超时预算取生效的站点或节点上游读取时限的 80%，最多 60 秒，给 Edge 留出返回 408 的时间。只映射下游 H2 读取超时，已发出响应头时无法改写状态码。

## Verification

使用 Linux x86-64 本地 Edge Debug 编译与独立 Go `net/http` HTTP/2 wire 客户端验证，输出 `ALL_HTTP2_FLOW_CONTROL_ISOLATION_GATES_PASS`。使用 Go HTTP2Config.CountError 记录接收 CANCEL 的实际时刻，约 60 秒。并发 GET、渐进 POST、耗时超过 60 秒的 32 MiB 下载和复位后的 GET 都在同一连接完成。测试不代表 Docker、ARM64 发布包或公网/NAT 测试完成。

2026-12-28 在 Linux amd64 上复测默认构建。修改前，未发送前言的连接在 65 秒后仍未关闭，站点读取时限为 5 秒时，停滞的上传收到 502。修改后，运行 `OPENFLARE_H2_READ_DEADLINES=1` 的同一脚本确认两种连接均按时关闭：未发送前言、首个 SETTINGS 帧未发完。分别在上传 0 字节和 1 字节后停止发送，均在约 4 秒收到 408，后续 GET 复用原连接。响应流控隔离、运行时冒烟测试、请求正文矩阵和 175 项 Edge 单元测试均通过。

## 参与模型及分工

GPT-6：据上游维护者复审意见核对原生 Pingora 0.9.1、收窄实现、编写独立协议级回归并验证。原有 HTTP/3 原生接入与策略架构由项目原贡献者确定，见 Git 历史。
