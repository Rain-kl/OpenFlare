# 独立的 Wasmtime 应用托管

- `compute/Cargo.toml` 构建 `openflare-compute`，保留同机 Unix socket 与现有 Noise Tunnel 调用协议。`edge/Cargo.lock` 移除 Wasmtime。
- 计算节点使用 `--server-url` 和 `--token-file` 出站同步。部署分配、摘要校验、准备及就绪续租由共享 `openflare-compute-call` 的 `control` 功能实现。同机 Edge Agent 继续使用相同的控制 socket 管理本地部署。主机指标映射复用 `openflare-probe`。
- 应用托管接收 HTTP 请求。工作区曾引入的异步调用并未发布，已移除其接口、任务注册、迁移与文档。应用自行管理业务任务、重试与结果。
