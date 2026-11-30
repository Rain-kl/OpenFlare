# 内网计算隧道转发

- 复用 Relay 的现有 Gateway 和 Connector 的现有 HTTP ingress。计算服务只注册 Noise 附着，专用隧道按固定 ID 绑定执行器的同机调用 socket。Relay 的 `--gateway-bind-ip` 支持将明文 Gateway 绑定到同机 TLS 代理可访问的回环接口。
- Relay、Connector 和执行器复用 Ed25519 验签。授权签名原文为 `of-compute-v1:<tunnel_id>:<deployment_id>:<caller_node_id>:<expiry_unix>`，随后是点号和无填充的 base64url 签名，公钥同样使用无填充的 base64url。收到重复调用标头、越权部署或过期授权时拒绝请求。
- 两处转发先取得并发名额，再按实际字节读取请求体。前置读包限时 2 秒，每跳最多缓冲 8 个请求，请求和结果均限 1 MiB。转发结果缓冲持有名额直到正文释放。启动上游 HTTP 交互后终止自动重试，防止响应丢失时重复执行。
- 修复 Relay 和 OpenFlared 在容器中误把自更新通知通道关闭当作重启。在真正收到重启通知时才进入重启分支。
- Tunnel 测试覆盖现有普通站点、CIDR 策略、Noise 转发、过期和越权、带未知长度的超限上传、并发慢上传和执行后回包丢失。Linux arm64 的 1 vCPU / 512 MiB 容器中，使用证书验证的 HTTPS 前置、真实 Relay、OpenFlared 和真实 WASI Component 跑通调用。管理端配置和授权在该次实测由本地夹具生成。
- 主控专用隧道注册、调用授权签发及 Edge 远程现役部署目录是下一阶段接入项。
