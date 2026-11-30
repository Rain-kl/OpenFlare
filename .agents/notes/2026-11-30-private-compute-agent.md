# 内网节点出站同步

- 管理接口可创建 `compute_node`，节点类型在创建时确定。沿用现有节点令牌、函数部署、准备尝试和就绪租约。内网节点的凭据只能进入计算 Agent 接口，站点配置、TLS 私钥、Pages 和 Edge WebSocket 仍按 Edge 节点授权。
- `openflare-compute --server-url … --token-file …` 内置计算节点 Agent。复用部署管理循环，校验分配目录与部署产物，续租就绪状态。主控明确拒绝节点令牌时关闭执行进程。
- 控制面回归验证节点之间的部署隔离及公开 Edge 与内网计算接口的认证边界。在临时 SQLite 主控和 1 vCPU、512 MiB 的 Linux arm64 容器中，使用真实 Agent、执行器和 WASI 部署包完成上传、准备、激活、续租和节点隔离。
