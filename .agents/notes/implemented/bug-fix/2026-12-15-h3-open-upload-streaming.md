# Agent Note: HTTP/3 未声明长度上传直达源站，保持 HTTP/2 协商

Status: implemented

## Problem

原生 HTTP/3 CustomSession 在接入 Pingora 之前会等待没有 Content-Length 的请求正文 FIN。合法的双工上传可能先等源站响应或继续发送数据，形成双向等待。此前贡献方案以“方法不是 GET/HEAD”推断请求有正文，并强制 HTTP/1.1 独占连接；它会错误影响没有正文的 OPTIONS/DELETE，且在源站支持 HTTP/2 时丢失正常的 ALPN 协商与复用。

## Decision

沿用现有 Pingora CustomSession 与同一 HttpProxy，使用 crates.io 已发布的 h3 0.0.9、h3-quinn 0.0.12，不引入 h3、rustls 或 Pingora 的 vendored 完整源代码。仍只对 GET/HEAD 或声明长度不超过 64 KiB 的正文做接入前有界预读。其余请求立即进入 Pingora，由 CustomSession 持续读取与转发 DATA；未声明长度时保留 **8 MiB** 累计上限，声明长度保留既有 **256 MiB** 上限。WAF、站点认证、限流和缓存仍走同一管线。声明长度的请求在校验完成前暂存成功响应，未声明长度的上传可在 FIN 前收到响应头。迟到的超限错误无法改写已发送的状态码，只能中止仍打开的响应流。

源站协议仍由 Pingora 的 ALPN 选择器决定，不在 select_upstream 强制从 H2H1 改成 H1。只有下游是 HTTP/3、请求为允许流式上传的 POST/PUT/PATCH、未声明 Content-Length、正文仍未读取至 FIN，且 Pingora **实际选择了 HTTP/1.1 上游**，才在 upstream_request_filter 应用自定义头之后设置 Connection: close，避免提前返回的源站响应与未结束的上传共用可回收的 H1 连接。HTTP/2 源站没有这一头部，保留复用。没有正文的 OPTIONS/DELETE 不进入该例外。

HTTP/3 TE: trailers 在 Edge 入口与 h3 解析器均按 ASCII 不区分大小写判断，避免两个校验层产生不一致的拒绝。Pingora 没有接收请求 trailers 的接口，合法的尾部字段在 Edge 丢弃。请求头格式错误或 Content-Length 与 DATA 不符时，使用 H3_MESSAGE_ERROR 复位请求流。

预读和流式上传共用 `read_body_chunk`。h3 负责帧解析，Edge 在丢弃尾部字段前检查连接控制字段、TE、Host 和 Content-Length。发现报文错误后直接复位流，向 Pingora 返回下游读取错误，避免再写 400。传输中断保留原错误。读取超时在响应头发出前返回 408，发出后只中止未结束的响应。

WAF 完整读到 FIN 后，回放队列里仍可能有数据，单看 `is_body_done()` 会把已结束的上传当成双工上传。此时用完整字节数补齐长度，部分预读保持长度未知。站点自定义头不能覆盖 HTTP/3 回源报文的长度或传输编码，否则 Pingora 可能跳过必要的分块编码。

原生 HTTP/3 ingress 的总体边界与同一策略栈的设计见 [HTTP/3 原生接入](../architecture/2026-12-07-http3-ingress.md)，本篇仅替代其中“未声明长度正文必须先等待 FIN”的旧决定。

## Alternatives considered

**继续接入前缓冲所有未知长度请求**：可预先核验完整正文和限制副作用，但会在早期响应和双工上传时造成请求永远无法完成。

**把所有没有 Content-Length 的方法都强制改为 HTTP/1.1 独占连接**：可掩盖个别 H1 回源等待，但会破坏无正文 OPTIONS/DELETE，以及有 HTTP/2 能力的源站正常复用，已由上游评审指出为回归。

**保留整个 vendored h3/Pingora/rustls 树**：便于控制所有协议状态机修复，但大幅增加贡献规模、许可证审计与后续安全升级成本；在公开 h3 更新已发布的条件下，不以复制大库替代清晰的本地边界。

## Consequences

收益：允许未声明长度的 HTTP/3 上传实时开始回源，源站可在 FIN 前发送响应，同时不影响无正文方法或 HTTP/2 源站协商。源码差异限于 Edge 和独立验收，没有完整依赖树复制。

代价与边界：HTTP/1.1 的未声明长度 POST/PUT/PATCH 处于连接单次使用的狭窄场景；若未来需要携带未声明长度正文的 OPTIONS/DELETE，应单独明确应用语义并补上对应测试。非法 HTTP/3 DATA、QPACK 及其他底层帧语义由发布版 h3 处理。2026-12-15 已用真实 QUIC 连接复现其独立缺陷：携带 `Content-Length: 3` 的 POST 先发送合法的空 `DATA(0)` 再发送 `DATA(3, "abc")` 和 FIN，在原版本得到 HTTP 400，改用流级错误后收到 H3_MESSAGE_ERROR，仍无法交付完整正文。根因在 h3 0.0.9 的 `FrameStream::poll_data` / `RequestStream::poll_recv_data` 对空 DATA 的处理，与本次 Edge streaming 修改无关，已存在的上游追踪为 [hyperium/h3 #372 — zero-length DATA frames cause recv_data() to report premature EOF](https://github.com/hyperium/h3/issues/372)，不另建重复 Issue；修复应由 hyperium/h3 维护。设置 `OPENFLARE_H3_EMPTY_DATA=1` 运行 `http3_runtime.py` 可复现。此检查要求交付完整正文，在发布版修复之前仍会失败。

## Verification

双工回归要求客户端在发送超过 64 KiB 的 WAF 检查前缀后、请求 FIN 之前实际收到响应头，随后继续上传。若启用正文检查，真实客户端发送 16 KiB 后暂停也可能与源站互相等待。WAF 要等到正文超过 64 KiB 或 FIN 才会放行。

在独立 Linux x86-64 Edge Debug 二进制上执行的 `cargo check --locked`、`cargo build --locked` 和 `components/edge/tests/http3_runtime.py` 已通过：与同一 Pingora 的 HTTP/1.1/HTTP/2 TCP fallback、WAF、缓存、认证、TLS 轮换和退出场景均保留；新增 POST/PUT/PATCH 未声明长度双工上传在客户端收到 HEADERS 后仍完整交付正文，并验证未声明长度超过 8 MiB 时返回 413；无正文 OPTIONS/DELETE 不强制关闭正常的 H1 回源连接。上述本地结果不代表 CI、实际公网/NAT 或 Docker 构建已经验证。

以上验证记录来自原 PR。合并后的错误处理、尾部字段校验和 WAF 回放调整仅做了静态审查。

## 参与模型及分工

GPT-6：对照上游维护者反馈、公开 h3 发行版和 Pingora 实际协议选择节点，完成 Edge 局部修改、测试与说明。HTTP/3 原生接入原有架构由项目原贡献者确定，见原始 Note 与 Git 历史。
