# Agent Note: HTTP/2 下游截止时间与流隔离

Status: implemented

## Problem

OpenFlare Edge 使用的 Pingora Core 0.9.1 在下游 HTTP/2 路径上缺少三个可独立触发的等待边界：TLS/ALPN 已完成但客户端不发送 H2 preface；客户端开始发送请求后停止提交 DATA；客户端停止读取响应并耗尽 HTTP/2 流控窗口。只设置连接空闲超时无法覆盖这些活动流。直接关闭共享 TCP 连接还会中断其他正常请求。

## Decision

在 `components/edge/vendor/pingora-core` 固定带 Apache-2.0 许可证的 Pingora Core 0.9.1 修订版，并从 Edge 的 `Cargo.toml` 使用 `[patch.crates-io]` 指向该版本；不复制另一份 HTTP/2 协议栈。

- `src/apps/mod.rs` 对 h2c preface 探测与 H2 连接握手设置 60 秒上限，覆盖握手完成后客户端停滞的情形。
- `src/protocols/http/server.rs` 将 `ServerSession` 的下游读截止时间转发给 H2 会话；`src/protocols/http/v2/server.rs` 在每次请求体读取时单独应用空闲截止时间。取得 DATA 后重新开始下一次读等待，不限制有效持续传输的总时长。
- 同一 H2 会话为每次响应流控等待设置 60 秒写截止时间；写入超过该截止时间时对**当前 stream** 发出 `RST_STREAM(CANCEL)`，不强制关闭连接或已正常运行的其他 stream。
- `src/proxy/request.rs` 对真实 HTTP/2 请求启用上述策略；HTTP/1.1 与 HTTP/3 不经过这个分支。当前下游请求体读截止时间取上游 read timeout 的 80%，限制在 250 毫秒至 60 秒。上游 read timeout 关闭时使用 60 秒，避免上游响应读取先超时并误报 502。
- `src/proxy/responses.rs` 将下游读超时映射为 HTTP 408，写超时保留 stream reset；只有确认属于 HTTP/2 的流局部超时才允许其他复用请求继续在该 TCP 连接上运行。

## Alternatives considered

**仅使用 H2 connection idle timeout。** 不需要修改第三方源码，但一个尚未完成的请求已经使该连接处于活动状态，空闲计时器无法界定其 DATA/flow-control 停滞；过短的连接计时反而误伤正常 sibling stream。

**等待 Pingora 的未来版本。** 避免 vendor 维护，但当前使用的 0.9.1 没有完整的三项截止时间控制；在可替换的依赖边界先修正实际缺陷，不将它们编码成应用层协议特例。

**在错误时关闭整个 HTTP/2 TCP 连接。** 简单但破坏多路复用语义，不满足其他 stream 在错误后继续请求的需求。

## Consequences

收益：三类停滞有确定的退出边界；流局部故障不会使共享 TCP 连接上的其他请求被强制终止。慢速但持续取得进展的请求仍可完成。

代价：需维护一份带许可证的 Pingora Core 源码补丁，并在更新官方 Pingora 时重新确认修复是否已被 upstream 收录。下游读截止时间目前从上游策略派生，响应写截止时间仍固定为 60 秒；需要独立配置时须由 Edge 性能策略的拥有者统一决定，不能增加临时环境变量。

## Verification

`components/edge/tests/http2_runtime.py` 在本地 Controller 与 origin 上启动真实 Edge，签发仅用于本次测试的 SAN 证书，并交给 Go 客户端作为本地信任根进行 TLS 证书链与 SNI 校验；`components/edge/tests/testdata/http2_stalled_stream.go` 使用独立 Go HTTP/2 客户端，观察握手、请求 DATA、响应流控等待、相邻请求与流复位后同一个 TCP 连接的复用。`testdata/` 是测试夹具而非产品 Go 包，不应与 C 级磁盘故障夹具混编。该入口不得依赖任何特定外部应用协议。

```sh
python3 components/edge/tests/http2_runtime.py /path/to/openflare-edge
```

2026-12-14 在 x86-64 Linux 的隔离 loopback Edge Release 二进制上，TLS ALPN=H2、preface 60 秒截止时间、请求体停滞对应 HTTP 408、响应流控停滞对应 RST_STREAM(CANCEL) 均通过。验证两个方向的同 TCP 连接 sibling stream 和 reset 后请求复用，按 13 秒间隔推进的小正文没有被错误中断。该次运行返回 `ALL_HTTP2_STREAM_DEADLINE_GATES_PASS`；Edge Rust 单元测试 161/161 通过。h2c 独立原始帧检查、ARM64、容器镜像和真实部署尚未执行，不能据此认定这些目标通过。

## 参与模型及分工

GPT-6：把 Pingora 0.9.1 的下游超时修订迁移至当前 OpenFlare 主线，完善流局部处理及独立 HTTP/2 验收工具；原始研究与修复记录保留在历史工作分支。
