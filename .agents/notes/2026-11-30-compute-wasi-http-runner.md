# WASI HTTP 本机执行器

- `openflare-compute` 是 `compute/Cargo.toml` 的独立二进制。Wasmtime `48.0.10` 兼容既有 Rust 1.95 工具链。默认 Edge 的 Cargo 依赖树不包含 Wasmtime。
- 执行器先校验完整 ZIP 摘要和入口摘要，再编译、链接和实例化 WASI HTTP Component。Rust 的标准库会引入环境、退出和终端接口，使用 Wasmtime 自带的空环境和终端实例。退出只终止对应调用。HTTP 出站始终返回拒绝，文件系统和套接字接口未注册。
- 每个进程预编译一个版本，在私有 Unix socket 接收 HTTP/1.1 请求。每调用创建独立 Store，限制线性内存、表、请求与响应字节、并发、fuel 和运行时间。
- Linux arm64 容器限制为 1 vCPU、512 MiB。真实 Rust Component 经 CLI 打包后，验证 ZIP 摘要错误和内容损坏拒绝、路径与查询透传、宿主环境不可见、出站拒绝、1 MiB 响应通过、过大响应返回 502、过大请求返回 413、并发饱和返回 503、Wasm trap 返回 502、死循环返回 504 后可继续调用、退出清理 socket。
- 同一受限容器内的调试制品完成 200 次顺序调用，本机 Unix socket p50/p95/p99 为 0.344/0.551/1.570 ms，进程 RSS 为 37380 KiB。需要随发布链路另测正式制品和跨节点路径。
