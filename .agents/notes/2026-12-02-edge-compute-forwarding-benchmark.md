# Compute 与 Pages 三节点转发验收

Linux arm64 容器内运行 release 构建，三台 Edge 用回环端口模拟两区。Compute 只在一台 Edge 接入，另外两台未开启接入。用站点域名和 SNI 逐台请求，三个入口均成功调用真实 WASI。Pages 仅在第三台预热，三个入口均返回相同的 Range 内容，没有读取权威源正文。断开一跳路径后，两种请求均经第三台 Edge 成功转发。测试控制器注入路由，区域过滤由 Go 区域部署测试单独验证。

在同一容器内，对同一个 HTTP 执行后端分别测直连和 Mesh。更新后，一跳小响应 p95 首字节额外耗时为 0.50 ms 和 0.86 ms（并发 1 和 4）。16 MiB 响应的一跳吞吐分别为 617 和 586 MiB/s，约为直连的 30% 和 38%。真实 WASI 经 Noise 接入时，1 MiB 响应的一跳吞吐为 116 MiB/s，单 Edge 接入为 180 MiB/s。回环大响应尚未达到 90% 的验收参考线。

单节点 Compute Mesh 转发接纳从 4 调到 8，每条共享 QUIC 连接允许 16 条双向流，收发流量窗口保持有界。提高响应拷贝缓冲区后，一跳 16 MiB 单并发吞吐由 470 MiB/s 升至 617 MiB/s。移除转发层独立的 10 秒总时限，保留握手期限和 HTTP 读取超时。6 和 8 并发请求均成功，持续发送约 11 秒的响应完整到达。首字节 9.5 秒的样本在直连和 Mesh 中均按相同的 HTTP 读取期限超时。

复测入口为 `components/edge/tests/runtime_smoke.py` 的 `--compute-pages-mesh` 和 `--compute-benchmark`，传入 release Edge、Compute 可执行文件和对应 WASI 包。基准默认也可只使用夹具后端。跨宿主机网络结果需另测。
