# 边缘执行器 Linux 原型

- Wasmtime `51.0.0` 的 arm64 和 amd64 CLI 按上游 release 的 SHA-256 校验。Rust `1.95.0` 和 `wasip2` `1.0.4` 生成 `115439` 字节的 `wasi:http/proxy` 组件，两个制品均完成 200 次循环 HTTP 请求。
- Rust 标准库引入的 `wasi:cli/environment@0.2.12` 在 Wasmtime `serve` 默认的 HTTP 链接器中未注册。显式开启 `-S cli=y` 后成功，因此执行器和包验证需核对实际 std 导入。只读容器关闭 Wasmtime 的编译磁盘缓存，且不给 guest 挂载宿主目录。
- workerd `1.20261129.1` 的 Linux arm64 制品执行基础 `fetch` Worker，返回并校验相同路径和查询参数。运行时体积、RSS 和本机 HTTP 延迟记入计算设计。
- amd64 试验在 arm64 宿主运行，测试结果仅用于兼容性判断。原生 x86 机器、实际 Worker 迁移、CoreMark 和执行器调度仍需验收。
