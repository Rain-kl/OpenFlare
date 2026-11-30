# Compute 请求流式传输

- Compute、Relay 和 Connector 复用 `http_body_util::Limited` 和流期限。链路持有转发槽位直到请求结束，断开连接时释放槽位并取消关联任务。
- Wasmtime 将请求体交给 WASI HTTP 流。响应在 guest 设置 outparam 后发送，正常终止等待 guest 运行结束。响应中的 `Content-Length` 改由传输层确定，避免已写完声明字节的响应掩盖随后的 guest trap。
- Noise 联测在请求体完结前等待执行器收到首块，在执行器发送完成标志前验证客户端收到响应首块。Linux Edge 另验证认证直连可切换到同版本副本并执行真实 Wasm。
