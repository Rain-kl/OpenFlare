# OpenFlare API 设计与演进检查清单

## 1. 路由与域归属
- [ ] 是否放在正确的路由注册文件（`v1/openflare_console.go`、`v1/admin.go`、`v1/user.go`、`v1/openflare_edge.go`、`v1/automation.go` 或独立 `v1/<domain>.go`）而非堆进 `router.go` / `v1.go`
- [ ] 鉴权中间件是否匹配资源敏感度（管理员双中间件 / 登录用户 / 节点 Token / Automation API Key）
- [ ] 集合路由是否通过 `httpx.RegisterCollection` 兼容有无尾斜杠
- [ ] 新域 / 对外 API 是否优先使用复数资源名词与清晰 HTTP 动词（仅状态跃迁动作使用子动作路径）

## 2. 响应信封与错误契约
- [ ] 成功是否统一返回 HTTP 200 + `response.OK(data)` / `response.OKNil()`
- [ ] 错误是否统一走 `response.Abort*`，绝不手写 `gin.H` 或 HTTP 200 返回错误
- [ ] 错误消息是否为模块 `errs.go` 的 camelCase 常量，未泄露 DB/内部堆栈
- [ ] 业务错误只在处理边界用 `pkg/logger` 记录一次

## 3. 分页、过滤与性能保护
- [ ] 管理列表是否采用 `{ total, results }` 并限制最大 `page_size`
- [ ] 百万级日志/时序/样本查询是否评估过 Cursor / Keyset 游标分页以避免深翻页与全表 `COUNT(*)`
- [ ] 排序与过滤字段是否有白名单校验
- [ ] 高成本或公开接口是否考虑限流（`429`）与批处理上限

## 4. 前向兼容性与演进
- [ ] 对既有接口的改动是否满足 Additive-Only（只增可选字段，不删改字段或收紧必填）
- [ ] 是否影响已部署的 Edge Agent / Relay / DNS Agent（至少保证 N-1 兼容）
- [ ] 存在并发写冲突的操作是否返回 `409 Conflict` 或具备版本号/幂等保护
- [ ] 业务逻辑是否沉淀在无 `*gin.Context` 依赖的 `logics.go` / `service.go` 中以支持后续多入口复用

## 5. MCP 与 CLI 自动化判定与契约（新增/重构控制面接口必查）
- [ ] 是否已评估该接口属于「Web 控制台独占」、「仅 CLI（`transports:["cli"]`）」还是「MCP + CLI」（**严禁新增 `transports:["mcp"]`，保证 `MCP <= CLI`**）
- [ ] 若涉及生成/轮换安装命令、访问令牌或录入外部明文密钥，是否已遵守**闭环凭证原则**留在控制台
- [ ] 是否优先聚合至现有 `*_list`（可选 `query` 参数）、`*_save` 或强枚举 `*_control` 端点，避免工具数量膨胀
- [ ] 请求体是否保持扁平强类型静态 Schema（禁用无类型 `action + payload: object` 万能袋）
- [ ] 是否在 `@x-automation` 声明合法的 `"cli": "<grp> <cmd>"`、正确 `transports` 与既有 Scope，并在 `docs/reference/mcp-cli-support.md` 留下条目与状态标注

## 6. 文档与门禁
- [ ] Swagger `@Success`（具体类型或 `response.Any`）与所有 `@Failure` 注释完整
- [ ] 是否已执行 `make swagger`（刷新 Swagger 与 `catalog.json`）及 `make code-check`
