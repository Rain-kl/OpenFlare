# Agent Note: HTTP/2 响应流控停滞只终止所属 stream

Status: implemented

## Problem

Pingora Core 0.9.1 的下游 HTTP/2 响应写入已经支持超时，但 Edge 没有为单个 H2 stream 配置它。客户端停止读取较大的响应时，代理可能一直等待窗口额度，影响当前请求的生命周期。此前贡献把整个 Pingora Core vendored 进来，以实现写超时和读超时；上游维护者要求优先复用发布版的已有写超时，避免贡献巨大的第三方源码树。

## Decision

继续使用 crates.io 的 Pingora Core 0.9.1，不在本贡献里维护源码副本。只对 HTTP/2 下游请求设置 60 秒的 `ServerSession::set_write_timeout`，Pingora 自己在等待 H2 flow-control 时按 stream 终止停滞写入。将 WriteTimedout 分类为当前下游流的中断，不额外写第二条 HTTP 错误响应，并通过 FailToProxy 允许现有 H2 连接承载其他请求；HTTP/1.1 路径和正常进行中的上传不设置该写入超时。

测试以真实 Edge、TLS 和 HTTP/2 客户端复现：大型响应阻塞客户端 flow-control 窗口时，同一个 TCP 连接上的 GET 请求仍完成；缓慢上传每隔 13 秒继续发送 DATA 并完成；过期的响应 stream 收到 CANCEL，随后新的 GET 仍复用原连接。独立测试客户端只信任临时签发的 SAN 证书，没有跳过 TLS 证书校验。

## Alternatives considered

**修改并 vendored 整份 Pingora Core**：能同时补上请求正文读超时，但引入独立维护的第三方源码和协议分叉，与当前目标中的最小贡献相冲突。

**响应流控超时后关闭整个 TCP 连接**：实施简单，但同一连接的并发 HTTP/2 请求、缓慢但持续有进展的上传与重用行为都会被破坏。

**只调连接级 idle timeout**：无法区分正在完成的 sibling stream 与已停止消费的单独响应，也无法证明多路复用隔离。

## Consequences

收益：只修改 Edge 请求与失败响应处理，无 vendored 依赖树；输出停滞的 HTTP/2 stream 有有界等待，其他 stream 与已有连接可继续使用。

限制：Pingora Core 0.9.1 的 `read_body_bytes()` 仍缺少请求正文读超时接口，因此**尚不保证无限停止发送 DATA 的请求 stream 在指定时间内自动中止**。这一需求需要后续在 Pingora 上游确定可靠、取消安全且只有正文数据进展才重置的时钟机制，不能用反复包裹单次 await 的计时器冒充已解决。

## Verification

使用 Linux x86-64 本地 Edge Debug 编译与独立 Go `net/http` HTTP/2 wire 客户端验证，输出 `ALL_HTTP2_FLOW_CONTROL_ISOLATION_GATES_PASS`。确认 60 秒左右的响应 flow-control 停滞后仅接收该流的 CANCEL；在停滞期间完成 sibling GET 与渐进 POST，并在复位后保持同一 HTTP/2 TCP 连接。测试不代表 Docker、ARM64 发布包或公网/NAT 测试完成。

## 参与模型及分工

GPT-6：据上游维护者复审意见核对原生 Pingora 0.9.1、收窄实现、编写独立协议级回归并验证。原有 HTTP/3 原生接入与策略架构由项目原贡献者确定，见 Git 历史。
