# 同机 Compute 的远端访问

Node 仍由 Edge Agent 管理版本。配置认证 HTTPS 后，执行器使用同一节点的专属令牌派生授权验证密钥。Edge 经控制 socket 采集 HTTPS 监听能力并上报，主控为就绪部署签发直连授权。本机访问优先使用 Unix socket，其他入口使用认证 HTTPS。
