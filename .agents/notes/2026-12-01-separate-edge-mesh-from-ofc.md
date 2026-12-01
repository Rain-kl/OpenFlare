# Edge 互联与 OFC 的职责

- `edge/src/mesh` 管理 QUIC 端点、邻居、节点证书、链路观测、图谱和路径授权。控制运行时拥有实例，并把入站流交给 OFC 或 Compute。
- OFC 持有缓存协议、候选缓存源、命中与读性能观测。Pages 和 HTTP 缓存分别从运行时取得同一 OFC 块池和对等缓存接口。
- Compute 直接读取 Edge 互联图，使用独立的调用协议和授权检查，最后一跳通过 Unix Socket。沿用发布协议中的 `ofc-*` 标识、QUIC 握手和监听配置，支持混合版本运行。
