# 安全模块表模型与本地运行时验证

WAF 规则组、IP 组、站点绑定、攻击防护组、请求白名单和 PoW 策略的生产表模型由 `security/internal/store` 管理。调用方使用不带 ORM 元数据的配置和查询类型。仍使用最小 SQLite 表结构的旧测试从测试夹具包建表。重新生成的 Swagger 与仓库版本一致。

扩展本地联调时，Edge 完成直连转发及修订应用回报，DNS 完成快照同步和 UDP 查询，openflared 与 Edge 建立活动挂载并转发 HTTP，Compute 心跳写入容量样本。固定测试 Edge 地址为本地监听地址，以免心跳报告的公网地址替换测试夹具。相同 SQLite 数据由 `a06ab620` 的 API 和 Worker 启动后，上述运行时继续连接，Edge 成功应用下一修订。

联调使用工作区中的开发版运行时。发布二进制兼容范围、隧道 TCP/UDP 和跨 Edge 切换、实际 WASM 调用与 Pages 文件交付仍需按迁移计划验证。
