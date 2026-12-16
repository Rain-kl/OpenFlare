# Agent Note: HTTP/3 入站：原生 Custom Session 而非本地中继

Status: implemented

## Problem

Pingora 0.9.1 没有原生 HTTP/3 下游监听器。要让 Edge 支持 H3 只有两条路：在 Pingora 前面再放一层 H3 终结器并把请求转成 HTTP/1.1/2 回环转发，或者把 H3 请求直接塞进 Pingora 的代理管线。

第一条路先实现了：H3 终结后经 localhost 的 HTTPS/HTTP2 relay 进入 Pingora。它能通过全部测试，但引入了一个额外的 TLS 握手、请求重编码、进程内密钥、spooling 需求与进程交接的凭据复杂度——**全部成本都来自那条中继边界本身**。

## Decision

### 直接复用同一个 `HttpProxy`

在 Pingora 的 TCP 监听 `PrebufferedHttpProxy` 与可选的 UDP/H3 acceptor 之间共享**同一个 `Arc<HttpProxy<ProxyService>>`**，直接调用其公开的 `HttpServerApp::process_new_http`。没有独立请求策略栈、没有额外 TCP 连接、没有重复 TLS 握手、没有 reqwest/HTTP2 分帧。

H3 入口校验请求并合并 Cookie 后，清除只属于传输层的扩展，把请求的 `http::request::Parts` 交给 `RequestHeader::from`。Pingora 直接接收 h3 已解析的 URI、HTTP/3 版本和请求头，保留同名字段的值顺序，无需重新解析路径或逐项复制。

普通响应和上传结束前暂存的响应共用 `H3Session::encode_header`。Pingora 保留原响应头，H3 只复制允许发送的字段，按原顺序追加同名值（如多条 `Set-Cookie`）。`http` 1.5 的 `HeaderMap` 首次插入可容纳六个不同键。超过六个键才预先统计过滤后的键数，避免按原始字段总数为被剔除的来源字段和重复值多分配空间。这个阈值只决定是否预分配，不限制响应头数量。

`pingora::protocols::http::custom::server::Session` 还提供 QUIC 对端的 `client_addr`、一个**合成的 TLS 1.3 `SslDigest`**（只用于把这条已认证的 H3 会话标记为 HTTPS，不记录协商的密码套件或握手元数据）、请求/响应流式、超时、完成与中止钩子。WAF / IP 日志、站点认证、PoW、缓存、Pages 与 Controller 审计全部留在同一个 Pingora 代理里。

删除 localhost TLS relay 配置与能力文件生成、旧 relay verifier、token/pool 逻辑与冗余的来源 IP / 协议版本变换。保留 421 跨 SNI 拒绝、0-RTT 拒绝、UDP 准入、有界正文与优雅排空。**HTTP/3 不再要求 TLS 监听限制在 loopback/wildcard**，因为已经没有内部回环跳。

### 传输层暂不替换

`tokio-quiche` 是维护者的建议而非硬性约束。普通 `tokio-quiche` 示例要求磁盘 PEM 私钥，与 Edge 的内存密钥环策略直接冲突；在未评估 `ConnectionHook::create_custom_ssl_context_builder` 的内存 SNI 回调前不换传输层。**不为换 QUIC 实现而引入文件系统私钥**。

### 握手密钥

每次握手仍按当前快照检查 SNI、站点开关和离线授权，再按证书 ID 与整条证书链的摘要查内存密钥环。只有第一次用于 H3 时，Edge 才从已安装的 OpenSSL 私钥构造 rustls `CertifiedKey`，后续握手复用它。并发首次握手可能各自转换，只有一份成功结果保留在密钥条目中；转换失败可重试，临时 PKCS#8 缓冲区用后清零。清空密钥环或替换条目后，新握手无法再从旧条目取钥，已取钥的握手可继续完成。

### 请求正文暂存

GET、HEAD 及声明长度不超过 64 KiB 的请求，会在进入 Pingora 前校验完整正文和 FIN。每份非空暂存正文用 `Bytes::from_owner` 持有对应的信号量许可。会话读完正文后，转发队列仍可能持有切片；最后一份切片释放时才归还额度。空正文校验完成后直接归还。请求并发许可仍覆盖响应写入和排空。

### 早期响应的暂存

直接 session 最初有 origin body 数据竞争：`finish()` 自己排空了待处理的 H3 上传，把 DATA 从 Pingora 的正常双工泵里偷走，导致"32 MiB 早期响应成功但 8 MiB 上传不完整"。修正为**只让 Pingora 的 body pump 读 DATA**；对于声明长度的上传，自定义 session 在请求 FIN/trailers 验证前，把早期成功的 origin 响应暂存到匿名临时文件（每流上限 64 MiB，最多 4 个并发 spool），超过上限返回 503，长度不一致时复位请求流。合法的请求 trailers 由 h3 解析后丢弃。未声明长度时，允许在 FIN 前回传响应。

延迟响应的写路径还修过一处取消安全问题：`flush_deferred()` 在 await 文件 IO 前就移除了 `self.deferred`，被 Pingora `custom_bidirection_down_to_up()` 的双工 `tokio::select!` 取消后，下一个 body 任务找不到暂存的头。现在只把**延迟响应发送端**放进一个 owned Tokio 任务，文件与 QUIC sender 由该任务持有，`JoinHandle` 是取消安全的，响应任务在共享发送流上继续前 await 它；一个 completion watch 让父 `forward()` 与请求准入许可在写完成期间保持存活（60 秒有界观察），SIGTERM 仍沿用全局 8 秒 QUIC 排空期限。

### 边界

可选 `--http3-listen` 与 Docker `OPENFLARE_EDGE_HTTP3_LISTEN` 启用 UDP，默认关闭；TCP 回退始终可用。禁用 0-RTT；限制并发连接、流、请求与请求体字节。用 `SO_REUSEPORT` 允许重叠的热升级（**不保证已建立的 QUIC 流连续，重连是预期行为**），禁用 QUIC 地址迁移以保持 WAF 的 IP 身份稳定。Extended CONNECT / WebTransport / Datagrams 与 H3 请求尾部支持范围受限。

`ProxyService::logging()` 在 `CustomSession::finish()` 之前被 Pingora 调用，因此 `logging()` 只对未完成的成功 H3 会话做最终化，再检查 `response_written()`；H3 的 `finish()` 负责排空请求 DATA 并验证 FIN/trailers 后才发出暂存响应。非 H3 会话保持原日志路径。

## Alternatives considered

**保留 localhost relay**。能让 H3 与现有管线解耦、改动局限在边缘，代价是每次请求多一次 TLS 握手与一次请求重编码，以及进程内密钥与 spooling。维护者评审明确拒绝了这条路的长期架构成本——**绿 CI 不构成保留它的理由**。

**改用 `tokio-quiche`**。是维护者提到的选项，但示例实现要求磁盘 PEM 私钥，与内存密钥环策略冲突；换传输层需要单独评估密钥轮换 API，不能为了一个假设收益放弃已实现的策略。

**为 H3 另建一条请求策略栈**。会让 WAF / PoW / 缓存 / 审计都要实现两遍，且两边必然漂移。

**所有早期响应都直接透传**。声明长度的上传需校验长度，仍要暂存成功响应。未声明长度的上传允许提前返回响应头，若随后超限，已发送的状态无法更改，只能中止仍打开的响应流。

## Consequences

收益：H3 请求与 TCP 请求走同一条管线，WAF / PoW / 站点认证 / 缓存 / Pages 只有一份实现；没有额外握手与请求重编码；TLS 监听不再因内部中继而被迫限制地址。

代价：自定义 session 要自己处理流式、超时、完成/中止与暂存，且必须精确理解 Pingora 的双工泵与 `finish()` 时序——早期响应的数据竞争与延迟写取消都是在这层踩出来的；`SslDigest` 是合成的，任何依赖真实密码套件信息的逻辑都不能放在这里。

已知边界（不可声称已解决）：公网 UDP 防火墙/NAT、重叠 `SO_REUSEPORT` 下的 QUIC 流连续性、扩展负载与完整普通 Edge 生命周期回归仍是 staging 门槛。曾有一次完整 H3 套件在 UDP 网络试验后于 `/early-h3-headers` 失败（`H3_FRAME_UNEXPECTED: First response frame is not headers`），同二进制另两次通过，**原因未确认**；新增的不变量能防止"HEADERS 之前写 DATA"，但单次通过不证明间歇问题已消失，必须作为 staging/CI 可靠性风险保留。

## 后续适用范围

关于没有 `Content-Length` 的请求在进入 Pingora 前等待完整 FIN 的旧决定，已经由 [HTTP/3 未声明长度上传直达源站](../bug-fix/2026-12-15-h3-open-upload-streaming.md) 取代。其他原生 CustomSession、内存证书、策略栈与运行时边界维持现有架构。
