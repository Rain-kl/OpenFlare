# Agent Note: RFC 9114/9204/9001 一致性由原生协议栈维护

Status: implemented

## Problem

现有 Edge HTTP/3 入口复用 Pingora HttpProxy，但 h3 0.0.8 和 rustls 0.23.46 在伪首部、控制帧、QPACK 关键流、QUIC TLS 扩展方面存在独立于应用的缺陷。正常业务请求通过不代表符合 RFC 9114、RFC 9204、RFC 9001。

## Decision

继续沿用[原生 Custom Session 决策](2026-12-07-http3-ingress.md)，保留 Quinn、h3-quinn、Pingora 和内存 SNI 证书环。在 components/edge/vendor/h3、vendor/h3/h3-quinn、vendor/rustls 保留带许可证的精确依赖版本，并通过 Cargo [patch.crates-io] 固定：这些 wire-level 规则属于协议库而非 ProxyService。

- RFC 9114：只允许唯一且先于普通字段的伪首部，拒绝连接专用字段、非法 TE、请求与响应伪首部混用；:scheme 不能为空，不能让 URI 库接受空字符串后只返回 HTTP 400，必须触发 H3_MESSAGE_ERROR。:path 对 HTTP(S) 不能为空；非 HTTP URI 允许空路径，必须用 EmptyTargetPath typed extension 保存原始空值，防止 http::Uri 的 / 占位符在重新编码时改变 wire-level 请求目标。严格检查 SETTINGS、CANCEL_PUSH、MAX_PUSH_ID、push stream 及控制帧有效载荷的完整性。服务端收到客户端开启的 PUSH 流时，一旦读取到流类型 0x01，立即使用 H3_STREAM_CREATION_ERROR 终止连接；不得等待可被对端无限延迟的 Push ID。控制流上的第一个 HTTP/3 frame 必须是 SETTINGS（即使前缀是未知/GREASE frame，也必须返回 H3_MISSING_SETTINGS）；SETTINGS 之后的未知扩展帧仍需被忽略；QUIC varint 跨 packet 分片不能误判。控制流在收到 SETTINGS 后被 RESET_STREAM 中止时必须返回 H3_CLOSED_CRITICAL_STREAM。错放在请求流的控制帧优先使用 H3_FRAME_UNEXPECTED；声明超大非 DATA 帧时执行有界缓冲。普通 CONNECT 只能携带 :method 与 host:port 形式的 :authority，省略 :scheme/:path；普通非 CONNECT 请求必须携带 :scheme/:path，Extended CONNECT 保留 :protocol/:scheme/:path。非 HTTP URI 允许没有 authority，解析器在 http::Uri 不能表达它时以 AuthoritylessScheme typed extension 保留原始 scheme；Edge 不支持该路由时用普通 HTTP 501 拒绝，不能误报 H3_MESSAGE_ERROR。GOAWAY 通告的是**首个不会处理的请求 ID**，不是已接受请求的最大 ID；QUIC 双向请求流编号每次递增 4，且乱序到达不能导致最高已接受 ID 回退。
- RFC 9220/9297：识别的布尔 SETTINGS_ENABLE_CONNECT_PROTOCOL (0x08) 与 SETTINGS_H3_DATAGRAM (0x33) 只能取 0 或 1；协议库的 Settings::insert 统一拒绝其他值并映射为 H3_SETTINGS_ERROR。不能用非零值一律视为 true；虽然 Edge 不启用相关功能，接收侧仍要正确验证已经识别的设置。
- RFC 9204：保持容量为零的静态 QPACK 配置，拒绝超过此容量的 encoder 指令；**本端 encoder 在零容量配置下不发送任何指令**（RFC 9204 §3.2.3），并通过独立 QUIC 读取本端编码器流验证。接收端能完整消费对端 Set Dynamic Table Capacity(0) 指令且不报连接错误；这种容忍不代表对端发送行为符合 §3.2.3（§4.3.1 强制报错的条件为新容量超过已协商的上限）；允许合法的 decoder Stream Cancellation；关键 encoder/decoder stream 的异常关闭按 H3_CLOSED_CRITICAL_STREAM 处理。QPACK 字段段前缀的 Encoded Required Insert Count 必须满足 MaxEntries/FullRange 的编码约束（包括容量 0–31 的边界）；无动态引用时可接受非负 Base，但负 Base 和越界的折返计数必须报 QPACK_DECOMPRESSION_FAILED。静态 QPACK 不意味着可以忽略关键流。
- RFC 9000：Quinn 的 read_chunk 是 cancellation-safe。h3-quinn 0.0.10 原先把 RecvStream 暂时搬到等待中的 Future，导致 poll_data Pending 时 stop_sending / recv_id 对 None 执行 unwrap，取消未结束的上传会 panic 且不能发送 H3_MESSAGE_ERROR。适配器现在持续持有 quinn::RecvStream，在 poll_data 中使用可安全取消的读 Future；STOP_SENDING 和 stream ID 始终可访问。现有上下游状态机不新增应用层绕路。
- RFC 9001：仅将正式扩展 quic_transport_parameters (0x0039) 视为有效，不允许过时草案扩展 0xffa5 代替它。
- RFC 9114 §6.2：WebTransport 扩展未在本端启用时，将单向流类型 0x54 立即按未知流处理，并以 STOP_SENDING(H3_STREAM_CREATION_ERROR) 中止接收；不能等待对端可能永远不发送完的 Session ID。若显式启用了此扩展，则保持完整的 Session ID 解析与会话路由。分别验证无 ID、截断 ID、完整 ID 和同时打开六条无 ID 流的行为。
- RFC 9000/9001/9002 的底层包格式、握手、拥塞控制由 Quinn/rustls 维护，本端不复制这些状态机。独立 aioquic/UDP 检查覆盖 QUIC v1 Version Negotiation、1200 字节 Initial 下限、Retry/token 验证、未确认地址前的 3 倍放大上限、ALPN 与证书/SNI 失败、1-RTT Key Update、同地址 CID 轮换，以及单个 Initial/Retry 丢包后的恢复；另外通过真实 262144 字节响应验证握手之后客户端/服务端的 1-RTT 单包丢失、服务端 1-RTT 乱序，均完成且同连接后续 GET 返回 HTTP 200。以初始每流 8192 字节、全连接 32768 字节的接收窗口验证 flow-control credit 增长及并行 GET；这些是有限场景验证，不是 Quinn 完整状态空间或拥塞控制算法的认证。
- HTTP/3 的 Content-Length 不符、请求尾部 HEADERS 含伪首部等格式错误时发出 H3_MESSAGE_ERROR 流错误，不以 HTTP 400 代替协议复位；已暂存的成功响应不得绕过正文完整性校验。小于等于 64 KiB 的已声明请求体由入口预读并验证 trailers，超出阈值的请求交由 H3 CustomSession 流式读取和验证；两条路径将 h3 解码器明确返回的 H3_MESSAGE_ERROR 传递为 QUIC 流复位，其他错误保留各自的拒绝与超时策略。没有 Content-Length 的 GET/HEAD 若带请求体，只按产品策略回复 HTTP 400，不能把这个可拒绝的 HTTP 语义误判成非法 framing。
- 未声明 Content-Length 的任何有正文请求方法都可以在 FIN 前得到回复；普通 HTTP/1.1（含自动 H2/H1 协商）回源采用单次连接以避免预读死锁，显式 H2-only 不改变。这里采用统一的请求方法规则，不保留针对单个方法的例外。
- 有效 request trailers 通过 H3 层校验，但现有 Pingora CustomSession 不支持转发请求 trailers；根据 RFC 9110 §6.5.1 丢弃它们，不把它们合并到初始首部，也不让其绕过 WAF。来自 HTTP/1.1 origin 的 response trailers 仍受 Pingora H1 实现限制。

当前不启用可选的 0-RTT、主动连接迁移和 HTTP Datagram/WebTransport 扩展；合法的功能选择与违反 MUST 协议规则明确区分。

## Alternatives considered

**整体改用 tokio-quiche 或 nghttp3。** 可获得其他协议实现，但会连带替换现有 Quinn/Pingora、证书与异步流模型，并产生额外回归成本。修复现有协议实现中的具体错误更符合当前 API 边界。

**把全部检查堆进 Edge HTTP/3 入口。** 表面上不需要维护依赖源码，但错误在 h3 帧解析、QPACK 控制流阶段已被误处理，应用入口无法完整修复连接级语义，也会使规则重复。

**接受 HTTP 400 或调整不合规的测试预期。** 能使正常请求继续工作，却无法满足 H3_MESSAGE_ERROR 等标准规定的状态机与错误类别，因此不采用。

## Consequences

收益：HTTP/3 协议处理由单一所有者验证，普通 HTTP 请求仍复用同一 WAF、缓存、日志与代理管线。代价：三份 vendored 库需跟踪 upstream 安全维护；完整测试必须覆盖 QPACK、TLS、QUIC STOP_SENDING 和 HTTP/3 错误码，不能仅依据业务成功或 h3spec 单次通过宣称整个 RFC 已认证。

## 后续简化条件

当前 Quinn + h3/h3-quinn 负责 HTTP/3/QUIC framing，Pingora 通过 CustomSession 复用已有的策略和回源管线。当未来 Pingora 自带经验证的 HTTP/3 下游监听、流生命周期及内存证书能力时，应以该原生路径替代自定义适配器，再通过同一组 RFC、WAF、缓存、流控、长请求与取消测试确认等价性。不能只因上游声明支持 QUIC 就删除现有边界。升级 h3、h3-quinn、rustls 或 Pingora 时，也须逐项对照当前 vendor 修复并清理已被上游完整包含的补丁，避免长期分叉。

## 参与模型及分工

GPT-6：以当前官方主分支重建公开贡献分支，整合 HTTP/3/QUIC 协议补丁、通用流式上传行为、Rust 与独立网络回归，维护文档及 CI。先前 HTTP/3 主体设计与提交由原作者和维护者完成，详见 Git 历史及 PR #82；该历史提交的代理型号无法从现有资料可靠确认。

## Verification

GitHub Actions 的 h3spec 客户端以同一个 `localhost` 同时作 DNS 地址和 TLS SNI；Edge 测试监听仅绑定 IPv4 `127.0.0.1`。有些 Linux runner 将 `localhost` 优先解析为 `::1`，导致测试发往另一个地址族而非协议错误；直接将客户端主机改成 `127.0.0.1` 又会失去 DNS 名称 SNI，证书解析失败。通过测试专用 `UdpPortForwarder` 在同端口 IPv6 loopback `::1` 上绑定 `IPV6_V6ONLY`，把 IPv6 UDP 数据转发到 IPv4 Edge，保持原始 `localhost` SNI 和 HTTP/3 测试语义；在运行 h3spec 前先用真实 QUIC 客户端验证 relay。这个方案不改变生产 Edge 监听器或证书选择。若 runner 没有 IPv6 loopback，回退到原 IPv4-only 测试路径；IPv6 单独受限不应强制启用。修订后 x86-64 Release 本地测试实证 IPv6 relay、h3spec 86/86、独立 115/115 HTTP/3/QPACK 和 17/17 QUIC/TLS 向量通过。GitHub CI 上的同等检查须独立观察，不以本地结果冒充远端通过。

2026-12-14 在新的公开贡献工作树 x86-64 Linux Release 二进制上执行的有限范围验收：h3spec 0.1.15 共 86 例、0 失败、1 pending；独立 aioquic HTTP/3/QPACK 向量 115/115、QUIC v1/TLS/recovery 向量 17/17；Edge Rust 单元测试 161/161；vendored h3 测试 274/274 加 8/8 doctests；完整 `http3_runtime.py`（HTTP/2/HTTP/1.1 TCP 回退、WAF、缓存、流控、长请求、SIGTERM/SIGQUIT 和 TCP 文件描述符升级）通过。这些具体场景不构成对全部 RFC 状态空间或 Docker/ARM64 发布包的认证。

统一的**有限时长、无 soak** 验收入口位于 components/edge/tests/http3_suite.py，串行运行 h3 与 Edge Rust 测试、h3spec、独立 aioquic 的 115 组 HTTP/3/QPACK wire vectors 与另外 17 组 QUIC v1 transport/TLS/recovery vectors、HTTP/1.1/HTTP/2 fallback、WAF、身份认证和缓存检查；对应独立 Python 依赖固定在 requirements-http3-conformance.txt。本轮还在独立 `.local/http3/audit` 副本中，以 Edge 实际使用的 `rustls-ring`/`runtime-tokio` 功能组合运行锁定版本 Quinn 0.11.12 和 quinn-proto 0.11.19 的上游测试：协议状态机 306 项通过，Tokio 适配层 22 项通过；三个明确标记的窗口压力测试保持 ignored，未运行。 GitHub CI 的 .github/workflows/test-openflare-edge.yml 在 amd64 上追加 h3 依赖库的协议测试和独立 h3spec+wire vectors，原有两架构的 Edge/安全检查保持不变。docker/Dockerfile.edge 必须 COPY components/edge/vendor/，因为 h3、h3-quinn、rustls 的 path patches 在容器构建时同样生效；.dockerignore 排除本地 .local/ 和 Serena 暂存数据。对未结束 POST 中的 Content-Length: 0 + 非法 DATA，验收需确认 H3_MESSAGE_ERROR；且真正的 Quinn 读等待期间发出 STOP_SENDING 的 Rust 测试不得发生 panic。构建缓存、Python 环境和日志仍必须位于工作树 .local/http3，不接触在线服务。持久化测试位于 components/edge/tests/http3_rfc_conformance.py 和 vendor/h3/src 的 Rust 单元测试；使用仅监听 127.0.0.1 的 Edge、Controller、origin，以及独立 h3spec 0.1.15 验证。对 GOAWAY 增加真实 QUIC 控制流的字节级边界回归（请求 ID 0 后通告 4）、尚未接受请求时的优雅区间、连续 GOAWAY 编号只能递减、QUIC 乱序水位及溢出边界测试；对 QPACK 增加真实 QUIC 指令流的零容量 update 和合法 Stream Cancellation 测试，并验证非法 Required Insert Count / Base 经实际请求 HEADERS 引发 QPACK_DECOMPRESSION_FAILED；单元测试覆盖零容量、容量 1–31、非零 FullRange、折返边界及 RFC 9204 示例。RFC 9114 请求伪首部测试覆盖普通 CONNECT、Extended CONNECT、无 authority 的非 HTTP scheme 及有 userinfo 的非法 authority；Rust 独立 QUIC 客户端和 Edge 接入验收确认合法但不支持的 CONNECT/custom scheme 返回 HTTP 501。新增字节级向量包括合法未知帧与空 trailers、非法请求伪首部及连接专用字段、DATA/HEADERS 顺序、关键 QPACK 流重复与 RESET，以及复位错误请求后同一 QUIC 连接上后续合法 GET 仍返回 HTTP 200。非法 trailers 伪首部在 1 字节预读和 65537 字节流式上传中均必须收到 H3_MESSAGE_ERROR，避免只检查单一请求路径。115 组独立测试还覆盖空 :scheme、:method/:path/:authority 及 :protocol、Host 与 :authority 不一致、禁止的旧 HTTP/2 SETTINGS、合法的未知 GREASE SETTINGS、QPACK 零容量下非法 Section Acknowledgment、正向 Insert Count Increment 和动态表写入；非法请求复位后同连接的合法 GET 仍必须成功。此外验证单向流在收到 stream type 前 FIN/RESET、未知流类型的 RESET 均不会错误关闭连接；DATA/HEADERS 帧在声明长度尚未满足时提前 FIN 必须触发 H3_FRAME_ERROR；布尔 SETTINGS 值 0/1 允许，2 必须触发 H3_SETTINGS_ERROR。另通过真实 QUIC 字节级测试验证 PUSH 流缺少 Push ID、Push ID varint 未完成时服务端均立即关闭连接；验证错误放置 PUSH_PROMISE、GOAWAY、MAX_PUSH_ID 的 H3_FRAME_UNEXPECTED，分片 QPACK decoder Stream Cancellation、非法容量更新，以及 POST 上传取消后同连接 GET 仍可成功。此外验证仅有 Host（无 :authority）的合法 HTTPS 请求、匹配的 Host/:authority、重复控制流和重复已知 SETTINGS，以及保留的 HTTP/2 SETTINGS 0x00/0x03；原生 h3 请求/响应流真实发送 DATA 后的 response trailers 并由客户端解码，证明 h3 层支持 trailing HEADERS，不能把 Pingora HTTP/1.1 上游的 trailers 丢失误归因于 QUIC。h3 的 request_sequence_check 不再依赖 100ms sleep：错误测试持续保留请求发送句柄直至收到实际协议级关闭，避免本地 H3_NO_ERROR 过早结束掩盖远端 H3_FRAME_ERROR。被禁用的 0-RTT 用例保持 pending，不算成功。针对 GNU/Linux x86-64 已用 `cargo build --locked --release` 完成优化构建，并在该 release 二进制上重复执行完整 RFC 网络用例和 Pingora 安全/缓存/回退场景。Dockerfile 所有 12 个本地 Cargo 包的 COPY 源路径通过静态核查，entrypoint / install / update / uninstall 的 shell 语法检查通过；当前环境缺少 Docker/Podman/Buildah 和 musl target，**不得**声称 Docker 静态镜像、ARM64 或 CI 已实测。临时源码对照、日志与实验结果保留在当前 worktree 的 .local/http3/。
