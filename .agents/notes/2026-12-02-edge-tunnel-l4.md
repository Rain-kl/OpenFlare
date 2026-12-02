# TCP 和 UDP 服务由 Edge 承载

接入仍使用 Edge 的单个 TCP Noise 端口。显式配置的 TCP/UDP 服务保留原服务端口。服务可放在已有有效 Tunnel 附着的 Edge，也可固定在同用户、同区域的指定 Edge。旧 Relay 上的固定服务允许提前选择接管 Edge，切区后使用该节点和原端口。保留原公网地址取决于宿主网络的地址接管。

现有 `openflared` 的 TCP/UDP 会话使用同样的服务名、协议和令牌派生。控制面核对区域与节点归属。Linux 测试用同一个 `openflared` 在单个 Noise 监听上同时验证 HTTP、TCP 和 UDP，经第二台 Edge 验证 HTTP Mesh 路径。
