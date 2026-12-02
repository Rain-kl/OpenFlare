# Edge 单端口接管 Tunnel

Edge 用现有 Agent 配置同步开启单个 TCP Noise 接入端口。连接器完成真实 HTTP 探活后，主控才发布该 Edge 为 Tunnel 的转发目标。同机请求走回环连接，其他入口复用已验证的 Mesh 链路。Mesh 流在写业务字节前等待目标确认，因此接入失败能重试备用路径，发送后交由客户端处理重试或重连。

主区域按节点所属用户筛选，子区域复用区域类型的节点标签。接入一个子区域的 Tunnel 可由同用户其他区域的 Edge 转发。新版 `openflared` 每轮探测稳定目标和一个轮换候选，约每 60 秒评估健康主连接，主路径失效时入口可立即尝试备用。旧 Relay 网关继续服务未切换的连接器。已有 L4 映射先保留原入口，待验证原地址接管后再撤旧 Relay。

Linux 验收入口为 `components/edge/tests/runtime_smoke.py EDGE --tunnel-mesh OPENFLARED`。测试启动两台真实 Edge 和一个实际 Connector，送 HTTP 请求到附着节点及对端 Edge，再关闭监听验证路由失效。Go 回归覆盖区域候选、跨用户拒绝和接入证明。
