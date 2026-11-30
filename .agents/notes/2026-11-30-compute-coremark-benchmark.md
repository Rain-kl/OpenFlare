# 计算执行器 CPU 基准

- `openflare-compute benchmark --component ./coremark.wasm` 在独立进程中运行固定摘要的 CoreMark v1.01 Component。使用 WASI SDK 34.0 构建，沿用执行器的 Wasmtime 48.0.10 与 Cranelift。两组 2 KiB 工作负载均验证种子 CRC、计时和标准输出。单列编译耗时，基准结果按配置版本比较。
- 在 Linux arm64、1 vCPU、512 MiB 容器中测得 29,123.39 次迭代每秒。性能组 10.301 秒，验证组 13.284 秒，编译和链接 1,004 ms。错误制品摘要被拒绝，单包和受管多版本 WASI 执行验证通过。
- 基准制品从上游固定版本构建。控制面资源上报、原生 amd64 测量和条件放置仍待接入。
