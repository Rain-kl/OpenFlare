# 单端口穿透握手和转发验证

当候选没有 HTTP 网关端口时，`openflared` 和 Compute 共用 Noise 接入探测。握手验证候选公钥，与原 rathole 的 Noise NK 配置一致。探测支持现有出站 HTTP CONNECT 和 SOCKS5 配置形态。是否已建立业务附着仍由已有服务验证决定。

HTTP/WS 转发可在已有流上启动。现有 Relay 监听和进程内字节流共用转发入口。端到端夹具通过单一 Noise 端口接入，验证 HTTP CONNECT 代理、错误公钥、网关授权和源站 CIDR 拒绝路径。控制面仍需接入 Edge 候选和附着配置，随后验证运行时接管。
