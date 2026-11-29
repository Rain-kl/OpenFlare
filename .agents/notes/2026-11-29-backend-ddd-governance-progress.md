# OpenFlare Go 主控后端代码结构与 DDD 治理进度文档

范围：仅覆盖 OpenFlare Go 主控后端（`cmd/server`、`internal/`、`pkg/`、`tests/integration/`），不包含 `edge/`、`dns/`、`tunnel/`、`frontend/`、`cmd/openflare/` 与 `shared/probe/`。

状态：M01–M23 全部完成（2026-11-29）。全量验证 `go test -count=1 -p 1 ./...` 通过（97 个包）。

## 目录

1. [M01 启动装配与配置 (`platform-bootstrap-config`)](#m01-启动装配与配置-platform-bootstrap-config)
2. [M02 路由与 HTTP 边界 (`router-http-boundary`)](#m02-路由与-http-边界-router-http-boundary)
3. [M03 公共基础设施包 (`pkg-shared-libraries`)](#m03-公共基础设施包-pkg-shared-libraries)
4. [M04 主库持久化、存储与迁移 (`infra-persistence-storage`)](#m04-主库持久化存储与迁移-infra-persistence-storage)
5. [M05 日志存储与分析批写 (`logstore-analytics`)](#m05-日志存储与分析批写-logstore-analytics)
6. [M06 异步任务调度与域事件 (`async-task-and-events`)](#m06-异步任务调度与域事件-async-task-and-events)
7. [M07 身份认证、验证码与认证源 (`auth-and-oauth`)](#m07-身份认证验证码与认证源-auth-and-oauth)
8. [M08 用户与令牌管理 (`user-and-access-token`)](#m08-用户与令牌管理-user-and-access-token)
9. [M09 自动化契约与 MCP/OAuth 授权 (`automation-and-mcp`)](#m09-自动化契约与-mcpoauth-授权-automation-and-mcp)
10. [M10 系统配置与模板管理 (`system-config-and-template`)](#m10-系统配置与模板管理-system-config-and-template)
11. [M11 运维诊断、更新与系统监控 (`admin-ops-and-updater`)](#m11-运维诊断更新与系统监控-admin-ops-and-updater)
12. [M12 通知推送引擎 (`push-notification`)](#m12-通知推送引擎-push-notification)
13. [M13 文件上传与资源统计 (`upload-and-assets`)](#m13-文件上传与资源统计-upload-and-assets)
14. [M14 站点、路由、源站与边缘配置编译 (`zone-routing-and-edgeconfig`)](#m14-站点路由源站与边缘配置编译-zone-routing-and-edgeconfig)
15. [M15 TLS 证书与 ACME 签发 (`tls-and-acme`)](#m15-tls-证书与-acme-签发-tls-and-acme)
16. [M16 WAF 规则编排与攻击防护 (`waf-and-security`)](#m16-waf-规则编排与攻击防护-waf-and-security)
17. [M17 多云 DNS 账号与故障切换指向 (`dns-account-and-cloudflare`)](#m17-多云-dns-账号与故障切换指向-dns-account-and-cloudflare)
18. [M18 SmartDNS 与网络质量探测 (`smartdns-and-network-quality`)](#m18-smartdns-与网络质量探测-smartdns-and-network-quality)
19. [M19 边缘节点、Agent 协议与实时运维 (`node-agent-and-realtime`)](#m19-边缘节点agent-协议与实时运维-node-agent-and-realtime)
20. [M20 内网穿透隧道与中继管理 (`tunnel-control`)](#m20-内网穿透隧道与中继管理-tunnel-control)
21. [M21 Pages 静态托管与发布归档 (`pages-hosting`)](#m21-pages-静态托管与发布归档-pages-hosting)
22. [M22 可观测性、看板统计、UptimeKuma 与 GeoIP (`observability-dashboard-kuma`)](#m22-可观测性看板统计uptimekuma-与-geoip-observability-dashboard-kuma)
23. [M23 集成测试基建与跨模块契约校验 (`integration-test-suite`)](#m23-集成测试基建与跨模块契约校验-integration-test-suite)

---

## M01 启动装配与配置 (`platform-bootstrap-config`)

涉及路径：`cmd/server`、`internal/platform/bootstrap`、`internal/platform/lifecycle`、`internal/platform/buildinfo`、`internal/infra/config`

### 发现的问题

1. **霰弹式修改与变更耦合 (`internal/platform/bootstrap`)**
   - `bootstrap/tasks.go` 集中枚举并导入 10 个业务包的 18 组任务常量、Handler 结构体与 Meta 结构体（`RegisterHandler` + `RegisterTaskMeta` 成对调用），任何业务域增改异步任务都要跨模块修改 `bootstrap`。
   - `bootstrap.go` 作为全局装配层直接依赖 21+ 个具体业务包，且内部混杂 4 类职责：缓存预热注册表、任务装配、域事件/回调接线、日志主库校验与初始化。
2. **偶然复杂性与死代码 (`internal/platform/bootstrap/bootstrap.go`)**
   - `CacheRegistry`、`RegisterCache`、`PreheatAllCaches`、`cacheRegistries` 与 `refreshLocks` 全库无外部调用，仅为单一 `repository.ConfigCacheType` 服务；`PreheatAllCaches` 永远返回 `nil` 却在外层做无效错误判断。
3. **架构腐化与全局状态 (`cmd/server/cli`)**
   - `reset_passwd.go` 作为 CLI 入口直接引入 `gorm.io/gorm`、`internal/infra/persistence`、`internal/model` 与 `internal/apps/oauth`，在命令层编写数据库事务、查询删除 `AccessToken` 并失效缓存；使用全局可变 flag 变量与 `log.Fatalf`，难以独立测试。
   - `root.go` 在 `rootCmd.PreRun` 与 `init()` 中重复绑定迁移钩子，并维护包级全局可变状态 `latestMigrationState`。
   - `all.go` 启动 `worker` / `scheduler` 失败仅打印日志而不返回错误或协同退出；`api`/`worker`/`scheduler`/`all` 存在重复的引导模板。
4. **全局隐式副作用与配置加载耦合 (`internal/infra/config`)**
   - `config.go` 在 `init()` 中执行文件系统搜索、环境变量读取、`flag.Lookup("test.v")`/`os.Args` 测试态探测、`log.Fatalf` 及全量配置 JSON 日志输出，导致任何包测试导入都会触发隐式 IO 与控制台输出。
   - `applyDefaults` 被重复调用两次，`applyClickHouseDefaults` 内混入 `isTest()` 逻辑；`configModel` 及其子结构体未导出，难以以纯函数方式构造与验证配置加载。
5. **脆弱/无效测试 (`bootstrap_test.go`、`reset_passwd_test.go`)**
   - `bootstrap_test.go` 在测试内调用 `dbConn.AutoMigrate(&model.PushEvent{})`，并硬编码断言英文展示文本 `adminLogin.Name != "Administrator login"`。
   - `reset_passwd_test.go` 通过篡改全局 `resetPasswdCmd.PreRun`、`usernameFlag`、劫持 `os.Stdin`/`os.Stdout` 测试，并依赖成功文案字符串匹配。

### 修复与治理措施

1. **收敛跨模块任务注册与运行期装配 (`internal/infra/task`、`internal/platform/bootstrap`)**
   - 在 `internal/infra/task/meta.go` 新增 `Definition` 与 `RegisterAll`，为 10 个包含异步任务的业务域补充显式 `RegisterTasks()` 入口（`upload`、`user`、`admin/push`、`openflare/tasks`、`cloudflare`、`dnsaccount`、`pages`、`tls`、`netintel`、`netquality`）。
   - `internal/platform/bootstrap/tasks.go` 改为调用各模块 `RegisterTasks()`，消除 `bootstrap` 对具体任务常量、Handler 与 Meta 结构的霰弹式依赖。
   - 拆分 `bootstrap.go` 为 `bootstrap.go`（装配入口）、`logdb.go`（日志主库一致性校验与 `logstore` 装配）、`runtime.go`（配置缓存预热与子系统启动），并删除未被任何外部模块调用的 `CacheRegistry` / `RegisterCache` / `PreheatAllCaches` / `refreshLocks` 冗余抽象。
2. **清除 CLI 入口层越界逻辑 (`cmd/server/cli`、`internal/apps/user`、`internal/repository`)**
   - 在 `internal/repository/user.go` 新增事务化 `UpdateUserPasswordAndRevokeTokens`，在 `internal/apps/user/logics.go` 抽取共享 helper 与公开用例 `ResetPasswordByUsername`，复用密码修改与 AccessToken 吊销/缓存失效流程。
   - 将 `cmd/server/cli/reset_passwd.go` 重构为基于 `newResetPasswdCommand()` 工厂和 `RunE` 的纯 CLI 适配层，移除对 `gorm`、`persistence`、`model`、`repository` 与 `oauth` 的直接依赖及全局可变 flag。
   - 在 `cmd/server/cli/root.go`、`all.go`、`api.go`、`worker.go`、`scheduler.go` 抽出 `runAllMigrations`、`prepareServiceRuntime`、`runSingleService` 共享启动流程，去除重复 `PreRun` 绑定与全局 `latestMigrationState`，并让 `all.go` 在 `worker` / `scheduler` 启动失败时明确报错退出。
3. **解耦配置加载的隐式全局副作用 (`internal/infra/config`)**
   - 导出 `Model` 与子配置结构体，新增纯函数式 `Load(LoadOptions)` 与独立 `viper.New()` 实例，合并重复的 `applyDefaults` 调用，将测试模式隔离收敛至 `applyTestModeOverrides` 与纯函数 `redactConfig`；测试态不再向控制台输出全量配置 JSON。
4. **测试治理**
   - 重写 `internal/infra/config/config_test.go`（YAML 加载、环境变量覆盖、TestMode 隔离、解析失败、`redactConfig` 脱敏不修改原对象）。
   - 重写 `cmd/server/cli/reset_passwd_test.go`（使用 `cmd.SetIn`/`SetOut` 隔离测试，移除全局 flag 与 stdout 劫持，补充空用户名与未知用户错误用例）。
   - 新增 `internal/platform/lifecycle/lifecycle_test.go` 验证优雅停机钩子执行与上下文超时控制；移除 `bootstrap_test.go` 对英文 UI 展示名称的硬编码断言。

### 验证结果

- `go test ./cmd/server/cli/... ./internal/platform/... ./internal/infra/config/... ./internal/infra/task/... ./internal/apps/user/... ./internal/repository/...` 全部通过。
- `golangci-lint run ./cmd/server/... ./internal/platform/... ./internal/infra/config/... ./internal/apps/user/... ./internal/infra/task/...` 0 issues。
- `go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M02 路由与 HTTP 边界 (`router-http-boundary`)

涉及路径：`internal/router`、`internal/router/root`、`internal/router/v1`、`internal/shared/httpx`、`internal/shared/response`

### 发现的问题

1. **抽象泄漏与跨层耦合 (`internal/router/router.go`、`internal/router/middlewares.go`)**
   - `router.go` 直接依赖具体业务包 `internal/apps/openflare/websocket` 以在 HTTP 停机时调用 `StopRuntimeLogStreams`，路由层越权感知边缘日志流实现。
   - `middlewares.go` 的 `loggerMiddleware` 硬编码了 `automation` 登录页路径 `/login` 与 `callbackUrl` 脱敏规则；`Serve` 函数内混杂 Redis Session 初始化细节与 HTTP 启动生命周期。
2. **霰弹式修改与巨型路由文件 (`internal/router/v1/openflare_console.go`)**
   - `openflare_console.go`（373 行）集中导入 19 个业务包并堆砌系统配置、看板、审计日志、节点、源站、代理路由、Zone、性能策略、WAF、PoW、TLS、Cloudflare、Pages、Tunnel 等 10 余个限界上下文的路由声明；相比同目录下已按模块自注册的 `automation.go`（`automation.RegisterAPI`），存在明显的架构演进不一致与变更耦合。
3. **规范偏离与重复逻辑 (`internal/router/root/frontend.go`、`internal/shared/httpx`)**
   - `frontend.go` 使用手写 `gin.H{"error_msg": "Method not allowed"}` 违反统一响应信封规范；硬编码 `strings.HasPrefix(path, "/api/")` 忽略了 `config.Config.App.APIPrefix`；`cleanPath + ".html"` 兜底逻辑存在连续两次重复检查。
   - `internal/shared/httpx/bind.go` 与 `parse.go` 对 `uint` / `uint32` / `uint64` 正整数路径参数校验存在重复实现；`httpx` 对 `BindJSON`、`IDParam`、`NamedIDParam`、`AbortNotFoundIfMissing`、`AbortBadRequestOnError` 与 `RegisterCollection` 缺少直接单元测试。

### 修复与治理措施

1. **消除路由层对具体业务包的越界依赖 (`internal/platform/lifecycle`、`internal/platform/bootstrap`、`internal/router`、`internal/automationcontract`)**
   - 在 `lifecycle` 新增 `OnBeginShutdown` / `BeginShutdown`，在 `bootstrap/runtime.go` 注册 `websocket.StopRuntimeLogStreams`；`router.go` 改为挂接 `lifecycle.BeginShutdown`，移除对 `openflare/websocket` 的直接导入，并抽取 `initSessionStore` 精简 `Serve`。
   - 在 `internal/automationcontract/contract.go` 新增 `ShouldRedactRequestQuery`，由 `router/middlewares.go` 调用，去掉路由中间件中硬编码的 `/login` + `callbackUrl` 业务判断。
2. **按限界上下文拆分 Console 路由 (`internal/router/v1`)**
   - 将原 373 行的 `openflare_console.go` 按领域拆分为 `openflare_console.go`（协调与系统/日志路由）、`openflare_traffic.go`、`openflare_node.go`、`openflare_security.go`、`openflare_tls.go`、`openflare_cloudflare.go`、`openflare_pages.go` 与 `openflare_tunnel.go`，显著降低单文件导入扇出与变更冲突。
3. **修复 Root 前端回落规范并统一 `httpx` 泛型参数解析 (`internal/router/root/frontend.go`、`internal/shared/httpx`)**
   - `frontend.go` 使用 `response.Err("Method not allowed")` 替代手写 `gin.H`，新增 `isBackendPath` 读取 `config.Config.App.APIPrefix`，并删除重复的 `cleanPath + ".html"` 探测分支。
   - 在 `internal/shared/httpx/parse.go` 与 `bind.go` 中用泛型 `parseUnsigned` 和 `positiveParam` 统一 `uint`、`uint32`、`uint64` 解析与非零路径校验逻辑。
4. **补充边界测试 (`internal/router/middlewares_test.go`、`internal/shared/httpx/httpx_test.go`、`internal/platform/lifecycle/lifecycle_test.go`)**
   - 新增 `OPTIONS` CORS 预检、`loggerMiddleware` 错误状态 Span 标记、自动化 OAuth 查询串脱敏契约、`BeginShutdown` 回调触发及 `httpx` 全套绑定/中止/集合路由单元测试。

### 验证结果

- `go test ./internal/router/... ./internal/shared/... ./internal/automationcontract/... ./internal/platform/...` 全部通过。
- `golangci-lint run ./internal/router/... ./internal/shared/... ./internal/automationcontract/... ./internal/platform/...` 0 issues。
- `go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M03 公共基础设施包 (`pkg-shared-libraries`)

涉及路径：`pkg/cache`、`pkg/cap`、`pkg/geoip`、`pkg/httppool`、`pkg/i18n`、`pkg/logger`、`pkg/mail`、`pkg/netintel`、`pkg/push`、`pkg/trace`、`pkg/util`

### 发现的问题

1. **孤儿协程/资源泄漏与规范违背 (`pkg/cache/disk`、`pkg/cap`)**
   - `pkg/cache/disk/cache_test.go` 硬编码相对路径 `"uploads/test_diskcache_*"` 在源码树创建临时目录，违反 `t.TempDir()` 测试约束。
   - `pkg/cache/disk.StartCleanupWorker` 与 `pkg/cap.NewMemoryStore` 启动后台 `time.Ticker` 协程，缺少 `Close`/`Stop` 退出通道与 `ticker.Stop()` 清理。
2. **代码重复与 linter 抑制坏味道 (`pkg/push`、`pkg/mail`、`pkg/util`)**
   - `pkg/push/email.go` 重复实现 `sanitizeEmailHeader`（与 `pkg/mail` 的 `sanitizeHeaderValue` 相同）；`email.go`、`lark.go`、`telegram.go` 重复提取 `title`/`content`/`level` 字段；`custom.go`、`lark.go`、`telegram.go` 重复校验 HTTP/HTTPS URL 前缀。
   - `pkg/push/lark.go` 使用 `//nolint:nestif,cyclop` 掩盖 130 行深嵌套卡片构建逻辑且重复构建两份 `larkCardContent`；`pkg/push/telegram.go` 使用 `//nolint:cyclop` 掩盖消息拼装逻辑。
   - `pkg/util/crypto.go` 在 `encryptBytes`/`decryptBytes` 中重复构建 AES-GCM；`pkg/util/network.go` 将 `net.IP` 转为字符串后再调用 `net.ParseIP` 判断私有地址；`pkg/util/value.go` 的 `Interface2String` 全库无任何调用方（死代码）。
3. **HTTP 客户端与响应边界缺陷 (`pkg/geoip`、`pkg/push`)**
   - `pkg/geoip`（`geojs.go`、`ipapi.go`、`ipinfo.go`）各自创建独立 `http.Client`，未复用 `pkg/httppool` 连接池与 OTel 链路追踪，且 `ipapi.go` 未检查非 200 状态码、三者均未限制响应体读取上限；`geoip.InitGeoIP` 在锁外读取全局变量 `CurrentProvider.Name()`。
4. **测试覆盖与无效测试项 (`pkg/cap`、`pkg/push`、`pkg/util`)**
   - `pkg/cap`、`pkg/util/crypto.go` 与 `pkg/push/lark.go` 缺少直接单元测试；`pkg/util/network_test.go` 的 `TestGetIP` 仅打印日志而无行为断言。

### 修复与治理措施

1. **消除后台协程泄漏与测试路径违规 (`pkg/cache/disk`、`pkg/cap`)**
   - 为 `pkg/cache/disk.Cache` 增加 `StartCleanupWorkerWithContext` 与幂等的 `StopCleanupWorker()`（配合 `defer ticker.Stop()`）；将 `pkg/cache/disk/cache_test.go` 所有测试目录迁移至 `t.TempDir()`。
   - 为 `pkg/cap.MemoryStore` 增加幂等 `Close()` 方法以安全终止清理协程和 `ticker`。
2. **清除重复实现与 linter 抑制 (`pkg/push`、`pkg/mail`、`pkg/util`)**
   - `pkg/mail` 导出 `SanitizeHeaderValue`，`pkg/push/email.go` 直接复用并移除重复的 `sanitizeEmailHeader`。
   - 在 `pkg/push/push.go` 抽取 `validateHTTPURL` 与 `extractMessageFields`；重构 `pkg/push/lark.go`（`buildLarkRequest`、`buildLarkCard`）与 `pkg/push/telegram.go`（`buildTelegramTexts`），消除 `//nolint:nestif,cyclop` 及重复卡片组装代码，并为响应读取加上 `io.LimitReader` 上限。
   - 在 `pkg/util/crypto.go` 抽取 `newAESGCM` 消除加解密重复构建；简化 `pkg/util/network.go` 直接使用 `ip4.IsPrivate()`；删除全库无调用方的死代码 `pkg/util/value.go`（`Interface2String`）。
3. **统一 HTTP 客户端与并发安全性 (`pkg/geoip`)**
   - 抽取泛型 `fetchGeoJSON[T]` 复用 `httppool.NewClient`、`http.StatusOK` 校验与 `io.LimitReader` 读取限制，消除 `geojs.go`、`ipapi.go`、`ipinfo.go` 重复 HTTP/JSON 样板代码；修复 `InitGeoIP` 直接日志输出 `nextProvider.Name()`。
4. **补充单元测试与行为断言**
   - 新增 `pkg/cap/cap_test.go`、`pkg/util/crypto_test.go`、`pkg/push/lark_test.go`，重写 `pkg/push/email_test.go`（本地 mock SMTP 端到端发送与头注入防护验证）及 `pkg/util/network_test.go`（替换仅打日志的 `TestGetIP`）。

### 验证结果

- `go test ./pkg/... ./internal/apps/cap/... ./internal/infra/diskcache/...` 全部通过。
- `golangci-lint run ./pkg/...` 0 issues；`tools/lint/update_go_license.sh --check` 通过。

## M04 主库持久化、存储与迁移 (`infra-persistence-storage`)

涉及路径：`internal/infra/persistence`（含 `idgen`、`migrator`）、`internal/infra/diskcache`、`internal/infra/objectstore`

### 发现的问题

1. **架构分层越界与重复持久化 (`internal/infra/objectstore/config.go`、`storage.go`)**
   - `objectstore/config.go` 直接导入 `gorm.io/gorm` 并通过 `db.DB(ctx).Transaction` 编写 `model.SystemConfig` 读写/upsert SQL，绕过 `repository` 并重复 `repository.SaveOrUpdateSystemConfig` 职责。
   - `LoadConfig` 与 `Active` 重复实现 5 秒缓存校验与 JSON 反序列化。
2. **测试规范违背与覆盖缺口 (`internal/infra/diskcache`、`internal/infra/objectstore`、`internal/infra/persistence/redis_test.go`)**
   - `internal/infra/diskcache/cache_test.go` 硬编码相对路径 `"uploads/test_diskcache_reload"`，违反 `t.TempDir()` 规范。
   - `internal/infra/objectstore/storage_test.go` 硬编码 `"/tmp/wavelet-test"` 且用固定 `time.Sleep(100ms)` 同步 Pub/Sub 订阅失效。
   - `internal/infra/persistence/redis_test.go` 未测试 `PrefixedKey`、`HSetJSON`、`HGetJSON`、`HDel`、`SetJSON`、`GetJSON` 等实际数据访问 helper。
3. **重复配置构建与过程式 `log.Fatalf` 耦合 (`internal/infra/persistence`、`migrator`)**
   - `migrator/clickhouse.go` 与 `persistence/clickhouse.go` 重复构建几乎相同的 `*clickhouse.Options`；`migrator/clickhouse.go` 在 5 处错误分支手动重复调用 `closeClickHouseDB(sqlDB)` 并直接 `log.Fatalf`。
   - `migrator/migrator.go` 散落 7 处 `log.Fatalf` 与重复的 `dbType()` 调用，主迁移流程难以作为纯返回错误函数独立复用与测试。
   - `persistence/postgres.go` 在 `initSQLite` 与 `initPostgres` 间重复构造 `*gorm.Config`；`postgres_logger.go` 存在重复的 `info`/`debug` switch 分支与毫秒换算表达式。

### 修复与治理措施

1. **修复 `objectstore` 越权持久化与重复缓存逻辑 (`internal/repository/system_config_admin.go`、`internal/infra/objectstore`)**
   - 在 `repository` 补充 `SaveOrUpdateSystemConfigWithDescription`，`objectstore/config.go` 通过 `repository` 保存存储配置，移除对 `db.DB(ctx)` 的直接事务读写及重复的 `upsertSystemConfig`。
   - 抽取 `parseConfigJSON` 与 `cachedConfigJSON` 共享 `LoadConfig` 和 `Active` 的 5 秒缓存校验与反序列化逻辑。
2. **清除硬编码测试目录与固定 Sleep (`internal/infra/diskcache`、`internal/infra/objectstore`)**
   - 将 `internal/infra/diskcache/cache_test.go` 与 `internal/infra/objectstore/storage_test.go` 的测试路径统一替换为 `t.TempDir()`，并将 `TestStorageCachePubSub` 中的固定 `time.Sleep(100ms)` 改为有界轮询验证。
3. **收敛 ClickHouse 客户端构建与迁移错误处理 (`internal/infra/persistence`、`migrator`)**
   - 在 `persistence/clickhouse.go` 导出 `NewClickHouseOptions(asyncInsert bool)`，消除 `migrator/clickhouse.go` 中的重复客户端配置组装；抽取 `runClickHouseMigrations` 并使用 `defer closeClickHouseDB(sqlDB)` 统一释放连接。
   - 在 `migrator/migrator.go` 抽取返回 `(Report, error)` 的 `runRelationalMigrations`，减少过程式 `log.Fatalf` 耦合。
   - 在 `persistence/postgres.go` 抽取 `newGORMConfig`，在 `postgres_logger.go` 合并 `"info", "debug"` 分支并抽取 `elapsedMillis`；在 `persistence/redis_test.go` 补充 `miniredis` 对 `PrefixedKey`、`SetJSON`/`GetJSON` 及 `HSetJSON`/`HGetJSON`/`HDel` 的单元测试。

### 验证结果

- `go test ./internal/infra/persistence/... ./internal/infra/diskcache/... ./internal/infra/objectstore/... ./internal/repository/... ./internal/apps/upload/...` 全部通过。
- `golangci-lint run ./internal/infra/persistence/... ./internal/infra/diskcache/... ./internal/infra/objectstore/... ./internal/repository/...` 0 issues；`tools/lint/update_go_license.sh --check` 通过。

## M05 日志存储与分析批写 (`logstore-analytics`)

涉及路径：`internal/repository/logstore`、`internal/infra/persistence/batchwriter`、`internal/model/analytics`、`internal/apps/openflare/logwriter`

### 发现的问题

1. **PostgreSQL/SQLite 存储单文件膨胀与双端结构失衡（Architectural Erosion / Shotgun Surgery）**
   - `internal/repository/logstore/postgres_store.go` 达到 1,940 行，将连接状态与冻结检查、节点访问日志读写与聚合统计、PG 月度分区清理、节点可观测数据读写与小时级聚合、用户访问日志存储及全部模型双向转换混于一体，而 ClickHouse 侧已按域拆分为 `ch_node_access_log*.go`、`ch_node_observability*.go`、`ch_user_access_log*.go` 等文件。
   - `userAccessLogGormStore.GetBrowserDistribution` 直接调用挂在 `*gormLogStore` 上的 `userAgentGroupCount`，方法归属错位。
2. **表名、TTL 常量、配置读取与批写逻辑多点重复（Change Coupling / Accidental Complexity）**
   - `analyticsmodel` 实体已实现 `TableName()`，但 `node_observability_filter.go` 与 `ch_node_access_log_filter.go` 又重复定义 `ch*TableName()` 包装函数并混在 filter 文件中。
   - `ch_node_observability_delete.go` 中 `DeletePingRecordsBefore` 借用 `chTableTTLDaysNodeMetricSnapshots` 常量，且与其余观测表的 `chMaterializeObsTTL` 逻辑重复；`cleanup.go` 中 `retentionDaysForDatabase` 与 `metricRetentionDays` 重复实现“读取正整数天数配置 + 校验 + 日志 + 回退默认值”。
   - `ch_node_access_log_writer.go` 重复实现 `chBatchInsert` 的 `PrepareBatch/Append/Send` 逻辑；`postgres_store.go` 中多个 `BatchInsert*` 与 `DeleteAll*`/`Delete*Before` 未复用统一泛型 helper，PG 与 CH 的异步写入入口（`InsertBatch`、`InsertMetricSnapshot` 等 5 个入口）也存在重复的“冻结检查 + 转换 + hook 入队”模板代码。
   - `internal/apps/openflare/logwriter/writer.go` 存在 5 个结构相同的 `flush*` 包装函数与 3 个结构相同的 `Queue*` 包装函数。
3. **无效测试项（Test Audit）**
   - `internal/repository/logstore/ch_maintenance_test.go` 中的 `TestCleanupModeConstants` 与 `TestTableTTLDaysMatchDDL` 仅断言本地 Go 常量等于硬编码字面量，并未校验真实 ClickHouse DDL 中的 `TTL` 定义，无法防范 DDL 与代码常量漂移。

### 修复与治理措施

1. **拆分 PG/SQLite 存储巨型单文件并修正归属 (`internal/repository/logstore`)**
   - 移除 1,940 行的 `postgres_store.go`，按域拆分为 `gorm_store.go`（公共基础与泛型 CRUD/迁移 helper）、`node_access_log_common.go`、`gorm_node_access_log.go`、`gorm_node_access_log_filter.go`、`gorm_node_access_log_stats.go`、`gorm_node_observability.go`、`gorm_node_observability_mappers.go` 与 `gorm_user_access_log.go`。
   - `userAccessLogGormStore.GetBrowserDistribution` 直接内聚至 `*userAccessLogGormStore`，不再错位挂载在 `*gormLogStore` 上；`BatchInsert`/`DeleteAll`/`ListForMigration` 复用 `batchInsertAnalyticsRows`/`gormDeleteAll`/`gormListForMigration`。
2. **统一双端过滤、批写、TTL 清理与入队/Flush 模板 (`logstore`、`logwriter`)**
   - 在 `node_access_log_common.go` 提取 `buildNodeAccessLogFilterWithDialect`、`normalizeSortDirection`、`enqueueNodeAccessLogs` 与 `enqueueObservability`，由 PG/SQLite 与 ClickHouse 共用；删除 `node_observability_filter.go` 与 `ch_node_access_log_filter.go` 中冗余的 `ch*TableName()` 包装函数，统一改用 `analyticsmodel.<Entity>{}.TableName()` 与 `chTable*` 常量。
   - 在 `clickhouse_store.go` 合并 `chConnErr` 至 `chConn` 并共享 `chBatchInsert`；在 `ch_maintenance.go` 补充 `chTableTTLDaysNodePingRecords = 30`、删除未使用的 `chCleanupMode*`/`chCleanupOutcome` 字段，抽取出 `chTruncateTable` 与 `chMaterializeTableTTL`，修复 `DeletePingRecordsBefore` 误借用 `NodeMetricSnapshots` 常量与 `captured_at` 语义隐患。
   - 在 `cleanup.go` 提取 `readPositiveDaysConfig` 合并 `retentionDaysForDatabase` 与 `metricRetentionDays`；在 `internal/apps/openflare/logwriter/writer.go` 提取 `newActiveStoreFlusher` 与 `tryEnqueue` 消除 5 处 `flush*` 与 3 处 `Queue*` 重复包装。
3. **清理无效测试并补充契约校验**
   - 删除 `ch_maintenance_test.go` 中的 `TestCleanupModeConstants`，将 `TestTableTTLDaysMatchDDL` 升级为解析 `internal/infra/persistence/migrator/goose/clickhouse/*.sql` 真实 DDL `TTL ... INTERVAL N DAY` 与 Go 常量交叉校验，并新增 `TestCHDeleteObservabilityTTLTargetsCorrectTableAndColumn`。
   - 在 `internal/model/analytics/user_agent_test.go` 补充 `TestParseOSName` 与 `TestParseDeviceType`。

### 验证结果

- `go test ./internal/repository/logstore ./internal/infra/persistence/batchwriter ./internal/model/analytics ./internal/apps/openflare/logwriter` 全部通过。
- `golangci-lint run ./internal/repository/logstore/... ./internal/infra/persistence/batchwriter/... ./internal/model/analytics/... ./internal/apps/openflare/logwriter/...` 0 issues。
- `go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M06 异步任务调度与域事件 (`async-task-and-events`)

涉及路径：`internal/infra/task`（含 `scheduler`、`worker`）、`internal/apps/admin/task`、`internal/apps/openflare/tasks`、`internal/listener`

### 发现的问题

1. **隐式 `init()` 副作用、并发安全缺口与死抽象 (`internal/infra/task`、`worker`、`scheduler`)**
   - `internal/infra/task/utils.go` 在 `init()` 中无条件创建全局 `RedisOpt` 与 `AsynqClient`，导致测试导入即实例化客户端且缺少停机关闭钩子；`executor.go` 未对 `AsynqClient == nil` 防御，空客户端直接 panic。
   - `handlerRegistry` 与 `taskCompletedHandlers` 缺少并发锁保护（`GetRegisteredAsynqTasks` 无锁遍历 map），`OnTaskCompleted` 未过滤 `nil` handler。
   - `worker/middlewares.go` 仅含空透传 `taskLoggingMiddleware`；`scheduler.GetAsynqClient()`、`scheduler/errs.go`、`errTaskMaxRetryExceeded` 均无外部调用方。
   - `scheduler.go` 中 `StartScheduler`/`StopScheduler` 混用 `schedulerOnce` 与无锁读取 `quitChan`，存在启停竞态风险且 `StopScheduler` 后无法重新启动。
2. **任务入队模板重复、Handler 越界与错误泄露 (`internal/infra/task/executor.go`、`internal/apps/admin/task`)**
   - `executor.go` 中 `DispatchTask` 与 `RetryTask` 重复实现“创建执行记录 → 注入 Trace 入队 → 失败回写 → 追加系统日志”流程，且回写失败用 `_ = repository.UpdateTaskExecution(...)` 静默丢弃错误；`ProcessTask` 与 `completeTaskExecution` 重复解析 `hideSuccessLogHeader`。
   - `internal/apps/admin/task/routers.go`（464 行）将校验、调度重载、`repository.*` 读写与 HTTP 绑定混写在一起；`CreateSchedule`/`UpdateSchedule` 重复校验 Cron/任务类型/Payload 并重载调度器；`ListTaskExecutions`/`ListSchedules` 向客户端透传底层 `err.Error()` 且返回手写 `gin.H`；`errs.go` 存在 4 个未使用的死错误常量（`InvalidTimeRange`、`UserIDRequired`、`TaskNotFailed`、`TaskMaxRetryExceeded`）。
3. **域事件分发模板重复与并发竞态 (`internal/listener`、`internal/apps/openflare/tasks`)**
   - `internal/listener` 下 `admin_login.go`、`node_security.go`、`smartdns.go` 重复实现订阅与分发逻辑，`AdminLoggedIn` 缺少 `nil` handler 防御，三者均缺少并发锁保护与独立测试。
   - `internal/apps/openflare/tasks/log_db_switch.go` 存在 `copyAccessLogs`/`copyUserAccessLogs`/`copyObsTable` 三套游标复制实现、`minTime`/`maxTime` 及 4 个 `last*ID` 样板函数，`validateSwitch` 硬编码目标库名字符串。
   - `internal/apps/openflare/tasks/register.go` 中 `UptimeKumaSyncHandler` 在无锁保护下读取 `lastUptimeKumaSyncTime` 存在并发竞态，且静默丢弃 `repository.GetBoolByKey`/`GetIntByKey` 查询错误。
4. **无效/弱化测试项 (`internal/infra/task/executor_test.go`)**
   - `TestRegisterAndGetHandler` 含冗余 `_ = testTaskType`；`TestAppendLogWithoutTaskID` 无断言；`TestProcessTaskSuccess` 与 `TestProcessTaskFailure` 注释说明无法调用 `ProcessTask` 而退化为直接调用 mock `Execute`。

### 修复与治理措施

1. **收敛隐式副作用、并发保护与生命周期管理 (`internal/infra/task`、`bootstrap`、`worker`、`scheduler`)**
   - 移除 `internal/infra/task/utils.go` 中的 `init()` 隐式创建客户端逻辑，新增线程安全的 `EnsureRedisOpt()`、`InitClient()` 与 `CloseClient()`，并在 `internal/platform/bootstrap/bootstrap.go` 的 `Init()` 中显式初始化并通过 `lifecycle.OnShutdown` 释放；`worker.StartWorker()` 与 `scheduler.StartScheduler()` / `ReloadScheduler(ctx)` 改用 `task.EnsureRedisOpt()`。
   - 为 `handlerRegistry` 与 `taskCompletedHandlers` 补充 `handlerMu`/`completedMu` 读写锁，`OnTaskCompleted` 增加 `nil` 过滤，`ProcessTask` 增加 `t.ResultWriter()` 判空；删除空转发中间件 `worker/middlewares.go`、`scheduler.GetAsynqClient()`、`scheduler/errs.go` 与未使用的 `errTaskMaxRetryExceeded`。
   - 重构 `scheduler.go` 的 `StartScheduler`/`StopScheduler` 启停锁机制并让 `ReloadScheduler(ctx context.Context)` 透传上下文。
2. **统一任务入队模板并按 `Handler → logics → repository` 分层治理 (`internal/infra/task/executor.go`、`internal/apps/admin/task`)**
   - 在 `executor.go` 提取 `enqueueAndTrackExecution` 合并 `DispatchTask` 与 `RetryTask` 的创建记录、Trace 注入入队、失败回写与日志记录流程，新增 `AsynqClient == nil` 防御与失败回写错误日志记录；提取 `hasHideSuccessLogHeader` 避免重复解析 Header。
   - 将 `internal/apps/admin/task/routers.go` 拆分为 `logics.go`（校验、排程业务与上下文透传重载）+ `routers.go`（薄 HTTP 绑定、复用 `httpx.PositiveUint64Param`、Swagger 注释与结构化 `ListTaskExecutionsResponse`）；消除 `CreateSchedule`/`UpdateSchedule` 重复校验，收敛内部错误仅写日志并返回安全文案，删除 `errs.go` 中 5 个未使用错误常量。
3. **统一域事件分发器并修复同步任务并发竞态 (`internal/listener`、`internal/apps/openflare/tasks`)**
   - 在 `internal/listener/dispatcher.go` 抽取泛型并发安全 `eventDispatcher[T]`，统一 `admin_login.go`、`node_security.go`、`smartdns.go` 的订阅与分发逻辑并补全 `nil` handler 保护。
   - 在 `internal/apps/openflare/tasks/log_db_switch.go` 提取泛型 `copyAnalyticsTable[T]` 与 `pickBoundaryTime`，合并 6 张表游标复制与时间边界比较重复代码并复用目标库常量；在 `register.go` 将 `lastUptimeKumaSyncTime` 检查收拢进 `uptimeKumaSyncMutex` 锁内并显式记录配置读取错误。
4. **测试治理**
   - 清理 `executor_test.go` 中的冗余与 mock-only 测试，补充 `TestDispatchTaskRejectsNilAsynqClient` 与 `TestProcessTaskUnregisteredHandlerReturnsError`；新增 `internal/listener/dispatcher_test.go` 与 `internal/infra/task/worker/worker_test.go`。

### 验证结果

- `go test -race ./internal/listener/... ./internal/infra/task/... ./internal/apps/admin/task/... ./internal/apps/openflare/tasks/... ./internal/platform/bootstrap/...` 与跨模块调用方测试（`tls`、`pages`、`node`、`admin/push`、`user`）全部通过。
- `golangci-lint run ./internal/listener/... ./internal/infra/task/... ./internal/apps/admin/task/... ./internal/apps/openflare/tasks/... ./internal/platform/bootstrap/...` 0 issues。
- `make swagger`、`go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M07 身份认证、验证码与认证源 (`auth-and-oauth`)

涉及路径：`internal/apps/oauth`、`internal/apps/cap`、`internal/apps/admin/auth_source`

### 发现的问题

1. **`internal/apps/cap`（PoW 人机验证）分层、并发初始化与测试问题**
   - **分层缺失与错误透传**：`routers.go` 直接持有业务流程，`Challenge`/`Redeem` 未经过 `logics.go` 也未用 `pkg/logger` 记录服务端错误，直接通过 `response.AbortInternal(c, err.Error())` 与 `response.AbortBadRequest(c, err.Error())` 暴露原始异常细节。
   - **Pub/Sub `sync.Once` 守卫失效缺陷 (`runtime_settings.go`)**：`runtimeSettingsManager.get()` 在 `listenerOnce.Do(startRuntimeSettingsInvalidationListener)` 内部才判空 `db.Redis == nil`；若启动早期 Redis 未就绪，将永久消耗 `listenerOnce` 并导致后续无法建立配置失效订阅。此外缺少监听停止/重置钩子，且 `parseRuntimeSettings` 对 5 个配置项存在重复整型/布尔解析代码。
   - **弱测试项 (`runtime_settings_test.go`)**：`TestIsRuntimeConfigKey` 仅断言两个静态 Key 的布尔返回值，缺少真实错误边界与 Redis Pub/Sub 失效验证。
2. **`internal/apps/admin/auth_source`（管理员认证源管理）分层耦合与抽象泄漏**
   - **Handler 过重**：`routers.go` 将参数绑定、OIDC Discovery 规范化、DB 读写及缓存失效全部耦合在一起，未拆出 `logics.go`。
   - **Change Coupling / 抽象泄漏**：本地重复实现私有 `normalizeIssuer`（与 `oauth/auth_source_resolver.go` 一致），由调用方代为剥离 `/.well-known/...` 再传入 `oauth.InvalidateOIDCProviderCache`，且以 `_ = repository.InvalidateAuthSourceCache(...)` 静默吞错。
   - **错误暴露**：`AbortInternal` / `AbortBadRequest` 直接透传底层 `err.Error()` 且未记录日志。
3. **`internal/apps/oauth`（OAuth/OIDC 与会话中间件）架构与复用退化**
   - **Handler/Logic 耦合**：`handler_authorize.go`（`GetLoginURL` 与 `Authorize` 大段重复 state 签发与 Redis 限流逻辑）、`handler_callback.go`、`handler_external_accounts.go` 与 `routers.go` 直接依赖 `*gin.Context` 完成业务逻辑并调用 `Abort*`，且直接返回内部错误字符串、静默丢弃 `db.Redis.Del` / `Expire` / `UpdateUserLastLoginAt` 错误。
   - **缓存与 Pub/Sub 模板重复 (`cache.go`)**：Token 缓存与 User 缓存分别复制两套 L1 Otter + L2 Redis + Pub/Sub 监听与失效逻辑，且大量静默忽略 Redis 读写与发布错误。
   - **偶然复杂性与冗余**：`routers.go` 残存无函数体的 `GetLoginURL` Swagger 注释；`Logout` 重复多分支类型断言而 `GetUserIDFromSession` 仅处理 `uint64`；`oauth_userinfo.go` 两处重复推导 `Username` 回退规则；`auth_source_resolver.go` 存在单行包装函数 `containsScope`；`oauth_test.go` 在 `init()` 直接生成 2048 位 RSA 密钥、`TestLogout` 仅发空请求断言 HTTP 200，且缺少限流/会话不匹配/登出失效缓存等关键用例。

### 修复与治理措施

1. **规范 `internal/apps/cap` 分层与修复动态配置订阅守卫**
   - 新增 `internal/apps/cap/logics.go` 承接 scope 规范化、Challenge 生成与 Redeem 核销逻辑，`routers.go` 仅做参数绑定与 `abortCapError` / `response.OK` 映射；`errs.go` 补充安全客户端错误信息，通过 `logger` 记录底层失败详情。
   - 修复 `runtime_settings.go` 中 `ensureInvalidationListener` 在 `listenerOnce.Do(...)` 内部判空 `db.Redis` 的缺陷（改为先判空再触发 `Do`），增加 `StopRuntimeSettingsListener()`（由 `ResetRuntimeSettingsForTest` 联动清理）及协程内 `defer cancel()`；抽出 `parsePositiveInt` / `parsePositiveSeconds` 消除重复配置解析。
2. **解耦 `internal/apps/admin/auth_source` 并消除跨模块抽象泄漏**
   - 拆分 `internal/apps/admin/auth_source/logics.go` 与 `errs.go`，将 ID/Name 解析、模型验证、CRUD 编排、冲突/缺失错误映射与多级缓存失效收拢至 logic 层；记录 `repository.InvalidateAuthSourceCache` 与数据库失败日志。
   - 在 `oauth.InvalidateOIDCProviderCache` 内部统一调用 `NormalizeOIDCIssuer` 完成 URL 规范化，移除 `admin/auth_source` 中重复的私有 `normalizeIssuer` 实现。
3. **重构 `internal/apps/oauth` 业务分层与通用两级缓存**
   - 新增 `internal/apps/oauth/logics.go` 承载 `prepareOAuthAuthorize` / `createOAuthAuthorizeURL`（合并 `GetLoginURL` 与 `Authorize` 的 state 签发与限流分支）、`processOAuthCallback` / `completeCallbackBind` / `completeCallbackLogin` / `registerOAuthUser` 及外部帐号查询解绑逻辑；`handler_*.go` 保持纯粹 HTTP/Session/事件边界；`DeleteExternalAccount` 复用 `httpx.PositiveUint64Param`。
   - 使用泛型 `oauthCache[K, V]`（`internal/apps/oauth/cache.go`）统一 Token 与 User 两套 L1 Otter + L2 Redis + Pub/Sub 失效与监听生命周期（附并发锁与 `defer cancel()`），并对 Redis 读写、状态删键、TTL 设置及 `UpdateUserLastLoginAt` 错误做可观测日志记录。
   - 强化 `GetUserIDFromSession` 支持 `uint64`/`float64`/`int`/`int64` 消除 `Logout` 重复类型判断；抽取 `applyUserInfoFallbacks`（`oauth_userinfo.go`）；移除 `containsScope` 单行包装（直接调用 `slices.Contains`）及 `routers.go` 残存孤立 Swagger 注释。
4. **测试治理**
   - 移除 `cap/runtime_settings_test.go` 中微弱的常数 Key 检查 `TestIsRuntimeConfigKey`，新增 `TestRuntimeSettings_LazyRedisAndPubSubInvalidation` 验证先 nil 后挂接 Redis 的 Pub/Sub 失效链路；`cap/routers_test.go` 补全空请求体、错误解答与未配置密钥分支断言。
   - 将 `oauth_test.go` 中的 RSA 测试密钥改为 `sync.Once` 惰性初始化，抽取 `extractSessionCookie`；把 `TestLogout` 升级为校验登出失效缓存与后续 `UserInfo` 拒访（401）的完整行为测试，并新增 `TestNormalizeOIDCIssuerAndProviderInvalidation` 与 `TestOAuthRateLimitingAndSessionMismatch`；`admin/auth_source/routers_test.go` 补充缺失 ID 安全错误边界与删除后缓存失效校验。

### 验证结果

- `go test -race ./internal/apps/oauth/... ./internal/apps/cap/... ./internal/apps/admin/auth_source/...` 与 `go test ./tests/integration/...` 全部通过。
- `golangci-lint run ./internal/apps/oauth/... ./internal/apps/cap/... ./internal/apps/admin/auth_source/...` 0 issues。
- `make swagger`、`go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M08 用户与令牌管理 (`user-and-access-token`)

涉及路径：`internal/apps/user`、`internal/apps/admin/user`

### 发现的问题

1. **`internal/apps/user`（用户认证、资料与访问令牌）分层退化与跨模块重复**
   - **Handler 承担核心编排**：`routers.go`（`Login`、`Register`、`Logout`、`ChangePassword`、`SendEmailCode`、`UpdateProfile`）与 `access_tokens.go`（`CreateAccessToken` 读配额、生成令牌、写库；`Delete/Rotate` 手写 `strconv.ParseUint`）直接包含业务规则、速率限制、输入校验并透传 `c.ShouldBindJSON` 底层错误。
   - **跨模块重复与类型不统一**：`user.Logout` 复制了 `oauth.Logout` 的三分支 session userID 类型判断与清理流程，且保存失败时错误映射为 `400 BadRequest`（与 Swagger `@Failure 500` 矛盾）。
   - **配置读取、SMTP 加载重复与空指针/吞错隐患**：`logics.go` 存在 5 个结构相同的 `is*Enabled` 配置读取函数；`isSMTPConfigured` 与 `tasks.go` 重复读取 4 项 SMTP 系统配置；`verifyEmailCode` 未判空 `db.Redis` 且多处使用 `_ =` 静默忽略 Redis 写/删与 `session.Save()` 错误。
   - **弱测试与覆盖缺口**：`TestEmailCooldownKeyIncludesScene` 仅断言内部 Redis Key 拼接格式，`TestGenerateVerificationCode` 仅测试随机串长度与字符；缺少 `Logout`、`UpdateProfile`、`Create/Rotate/DeleteAccessToken`（含配额与越权创建管理员令牌）及登录限流测试。
2. **`internal/apps/admin/user`（后台用户管理）脆弱错误匹配与逻辑重复**
   - **脆弱字符串匹配 (`routers.go`)**：`abortUserLogicError` 依赖 `[]string` 精确字符串切片区分 400/403/500，任何文案微调都会导致业务校验错误静默退化为 `500`。
   - **Token 失效逻辑重复与吞错 (`logics.go`)**：`updateUserStatus`、`deleteUser`、`updateUser` 三处重复编写“查用户 Token -> 写库 -> 失效 User 与 Token 缓存”，且均以 `tokens, _ = repository.ListAccessTokensByUserID(...)` 静默丢弃查询错误；`updateUser` 修改邮箱校验未复用 `CountUsersByEmailExceptID`。
   - **校验常量重复与测试缺失**：`admin/user/routers.go` 重复定义 `minPasswordLength = 8` 且保留了全部请求/响应 DTO；`admin/user/routers_test.go` 完全缺少对 `UpdateUser`（自我降权阻止、邮箱冲突、重置密码联动失效 AccessToken 缓存）的测试。

### 修复与治理措施

1. **下沉 `internal/apps/user` 业务逻辑与跨模块 Logout 去重**
   - 将 `Login`、`Register`、`SendEmailCode`、`ChangePassword`、`UpdateProfile` 与 `AccessToken`（`List`/`Create`/`Delete`/`Rotate`）的输入校验、速率限制、邮箱验证、配额检查与密钥生成完整收拢至 `internal/apps/user/logics.go`（纯 `context.Context` 接口），`routers.go` 与 `access_tokens.go` 仅保留参数绑定、`httpx.PositiveUint64Param`、Session/事件边界与统一 `abortUserError` 映射，不再向客户端透传 `c.ShouldBindJSON` 底层错误或混合 400/500 语义。
   - 在 `internal/apps/oauth/session_context.go` 提取 `ClearLoginSession(ctx, c)`，使 `oauth.Logout` 与 `user.Logout` 共用同一份会话清理、审计日志与用户缓存失效流程，并按 Swagger `@Failure 500` 规范上报保存失败。
   - 统一 `readBoolConfig(ctx, key, defaultVal)` 与 `loadSMTPConfig(ctx)` 消除 5 处配置开关重复及 `isSMTPConfigured`/`tasks.go` 重复读库，补充 `db.Redis == nil` 安全守卫、`net/mail.ParseAddress` 邮箱格式校验，并为所有 Redis/DB/Session 异常路径补齐 `logger` 日志。
2. **重塑 `internal/apps/admin/user` 错误边界与缓存联动**
   - 引入结构化 `apiError` 与 `abortAdminUserError`，彻底移除 `routers.go` 中脆弱的字符串切片匹配；将请求/响应 DTO、`minPasswordLength` 常量及转换逻辑移入 `logics.go`。
   - 抽取 `loadUserTokensBestEffort` 与 `invalidateUserAndTokensCache` 统一状态禁用、用户删除、资料/权限变更时的 User+Token 缓存清理并记录 Token 查询警告；`updateUser` 改用 `CountUsersByEmailExceptID` 校验邮箱冲突并补齐全部仓储层失败日志。
3. **测试治理**
   - 删除 `user/routers_test.go` 中耦合内部 Key 格式的 `TestEmailCooldownKeyIncludesScene` 及孤立随机串格式测试 `TestGenerateVerificationCode`；新增 `TestAccessTokenLifecycleAndQuota`、`TestUpdateProfileLogoutAndLoginRateLimit`（含 `SendEmailCode`、`UpdateProfile`、`Logout` 与登录失败限流），并在 `admin/user/routers_test.go` 补充完整的 `TestUpdateUser` 套件。

### 验证结果

- `go test ./internal/apps/user/... ./internal/apps/admin/user/... ./internal/apps/oauth/...` 通过（完整竞态含 `cmd/server/cli` 与 `tests/integration` 亦在微调 `strings.Cut` 前全部通过）。
- `golangci-lint run ./internal/apps/user/... ./internal/apps/admin/user/... ./internal/apps/oauth/...` 0 issues。
- `make swagger`、`go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M09 自动化契约与 MCP/OAuth 授权 (`automation-and-mcp`)

涉及路径：`internal/apps/openflare/automation`、`internal/automationcontract`

### 发现的问题

1. **`internal/automationcontract` 测试缺失与重复反序列化 (`contract.go`)**
   - `Operations()` 每次调用均重新反序列化内嵌 `catalogJSON`，在高频查询或初始化路径引入不必要的重复解码开销。
   - `internal/automationcontract` 完全缺少单元测试，核心契约校验（`Validate`、`PathAndQuery`、`JSONBody`、`JSONInput` 重复键/严格类型校验、`validateStructuredArgument` 嵌套深度限制、`HTTPOrigin`、`ShouldRedactRequestQuery`）缺少自动化守护。
2. **`internal/apps/openflare/automation` 抽象泄漏、局部重复与隐晦错误忽略**
   - **抽象泄漏 (`settings.go`)**：`getMCPSettings` 通过 `id[3:11]` 直接按固定切片偏移截取 `site.id()` 字符串拼接 `ClientName`，隐式依赖 `site.id()` 前缀 `"of_"` 与长度实现细节。
   - **重复实现 (`sites.go`、`ping.go`、`settings.go`、`pages.go`)**：`createSite` 与 `reorderPingTasks` 分别手写十进制正整数 ID 切片解析；`reorderPingTasks` 复制了 `listPingTasks` 的完整结果组装逻辑；`summarizeSite` 为复用 `summarizeDomain` 构造临时 `model.ZoneDomain` 实例；`settings.go` 与 `pages.go` 重复分发 `browserAdmin(c)` 的三类鉴权错误。
   - **细节隐患 (`auth.go`、`oauth_endpoints.go`、`ping.go`)**：`randBytes()` 未检查 `crypto/rand.Read` 返回值、`client()` 未检查 `url.Parse` 错误；`oauthServer()` 总是返回第二个返回值而大多数调用方将其丢弃；`ping.go` 存在硬编码间隔 `60` 及重复的 `TaskInput` 字段映射。

### 修复与治理措施

1. **修复 `internal/automationcontract` JSON 数字校验缺陷与重复解码**
   - 修复 `structured.go` 因 `decoder.UseNumber()` 生成 `json.Number`（底层类型为 `string`）导致 `jsonschema.Validate` 将 JSON 数字误判为 `"string"` 的缺陷：在 `readJSONValue` 中显式将 `json.Number` 转换为 `int64`/`float64`，使数组与对象内的数字/字符串类型约束严格生效。
   - 在 `contract.go` 使用 `sync.OnceValue` 缓存 `catalogJSON` 反序列化结果并通过 `slices.Clone` 返回独立切片，消除高频初始化与查询时的重复 JSON 解析。
2. **消除 `internal/apps/openflare/automation` 抽象泄漏与重复代码**
   - 在 `auth.go` 为 `instance` 增加 `clientName()` 方法取代 `settings.go` 对 `site.id()` 字符串偏移量 `[3:11]` 的切片截取；增加 `rand.Read` 错误检查并抽出 `resolveBrowserAdmin` / `browserAdminError` 统一处理 `settings.go` 与 `pages.go` 的浏览器管理员鉴权错误映射。
   - 在 `oauth_endpoints.go` 补全 `url.Parse` 错误检查并提供 `oauthProvider()` 包装消除无效返回值的丢弃；在 `operations.go` 抽取 `parseRecordIDList` 与规范化 `inputInt`，合并 `sites.go`（`createSite`）与 `ping.go`（`reorderPingTasks`）的正整数 ID 列表解析；在 `sites.go` 抽取 `summarizeDomainRecord` 避免 `summarizeSite` 构造临时 `model.ZoneDomain` 模型；在 `ping.go` 抽取 `mapPingTaskInput` 与 `defaultPingIntervalSeconds`，`reorderPingTasks` 直接复用 `listPingTasks`。
3. **测试治理**
   - 新增 `internal/automationcontract/contract_test.go`，全面覆盖目录副本隔离、`Operation.Validate` / `PathAndQuery` / `JSONBody` / `JSONInput`（重复键/严格类型/多余尾部数据）、`validateStructuredArgument`（JSON 嵌套深度、重复键、数字与字符串类型强校验）、`HTTPOrigin` 与 `ShouldRedactRequestQuery`。
   - 在 `internal/apps/openflare/automation/probe_test.go` 补充 `TestInstanceClientNameAndRecordIDListValidation`。

### 验证结果

- `go test -race ./internal/automationcontract/... ./internal/apps/openflare/automation/...` 全部通过。
- `golangci-lint run ./internal/automationcontract/... ./internal/apps/openflare/automation/...` 0 issues。
- `make swagger`、`go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M10 系统配置与模板管理 (`system-config-and-template`)

涉及路径：`internal/apps/admin/system_config`、`internal/apps/config`、`internal/apps/admin/template`

### 发现的问题

1. **`internal/apps/admin/system_config` 逻辑/路由职责倒置与敏感错误暴露**
   - **职责倒置 (`routers.go` <-> `logics.go`)**：`logics.go` 反向调用定义在 `routers.go` 的 `isProtectedConfigKey`、`validateAndMergeStorageConfig`、`invalidateSystemConfigCaches` 和 `invalidateCachesAfterConfigUpdate`；同时约 150 行存储配置验证、SMTP 测试、敏感配置掩码与请求 DTO 堆叠在 `routers.go` 中。
   - **重复检查与脆弱错误映射**：`CreateSystemConfig` 在 Handler 与 Logic 层重复校验 `isProtectedConfigKey`，通过 `err.Error() == ...` 精确比对文案决定状态码，并直接通过 `AbortBadRequest` / `AbortInternal` 透传 `ShouldBindJSON` 与底层存储/DB 错误且未记服务端日志；`errs.go` 存在未使用的 `ConfigKeyRequired`/`ConfigValueRequired` 常量。
   - **静默吞错 (`TestSMTP`)**：读取 `ConfigKeySMTPPassword` 失败时直接按空密码继续而未打警告日志。
2. **`internal/apps/config` 直接 DB 调用与测试盲区**
   - **分层与日志缺失 (`routers.go`)**：`GetPublicConfig` 直接调 `repository` 并透传 `err.Error()`；`GetRobotsTXT` 在读取 `ConfigKeySearchEngineIndexingEnabled` 发生非缺失类错误时静默降级而无日志。
   - **测试缺失与脆弱等待 (`routers_test.go`、`system_config_cache_test.go`)**：完全缺少 `GetRobotsTXT` 单测；缓存测试依赖固定 `time.Sleep(50ms)` 等待异步 Redis 广播。
3. **`internal/apps/admin/template` 脆弱错误边界与死常量**
   - `routers.go` 通过 `err.Error()` 字符串匹配处理 `TemplateKeyExists` / `SystemTemplateCannotDelete`，将模型 `Validate()` 校验失败直接跌落为 `500` 且未记录 DB 错误日志；`ListTemplates` 绕过统一错误处理直接透传 `err.Error()`；`errs.go` 留有多余未用常量；测试缺少 `UpdateTemplate` 无效模板语法/404 与 `DeleteTemplate` 404 边界用例。

### 修复与治理措施

1. **理顺 `internal/apps/admin/system_config` 分层职责与错误边界**
   - 将受保护 key 检查、`maskSensitiveConfig`、`invalidateSystemConfigCaches` / `invalidateCachesAfterConfigUpdate`、存储配置合并验证、SMTP 测试以及全部请求/响应 DTO 统一迁回 `logics.go`；`routers.go` 仅作绑定与响应转发，消除 `logics.go` 对 `routers.go` 的反向依赖及 `CreateSystemConfig` 重复检查。
   - 在 `errs.go` 定义结构化 `apiError` 与 `abortSystemConfigError`，清理未使用的 `ConfigKeyRequired`/`ConfigValueRequired`，隐藏 `ShouldBindJSON` 与 DB/驱动原始错误并补充服务端 `logger` 日志；修复 `TestSMTP` 静默忽略 DB 密码读取异常。
2. **解耦 `internal/apps/config` 并完善测试覆盖与稳定性**
   - 新增 `internal/apps/config/errs.go` 与 `logics.go`，由 `loadPublicConfigs` 与 `buildRobotsTXT` 封装仓储访问与错误日志，`routers.go` 不再直调 `repository` 或暴露 `err.Error()`。
   - 在 `internal/apps/config/routers_test.go` 新增 `TestGetRobotsTXT`，并将 `system_config_cache_test.go` 的固定 `time.Sleep(50ms)` 替换为轮询等待辅助 `waitForSystemConfigValue`。
3. **修复 `internal/apps/admin/template` 校验返回码与死常量**
   - 引入结构化 `apiError` 与 `abortTemplateError`，将请求 DTO 迁入 `logics.go`、清理 4 个死常量，并修复 `tmpl.Validate()` 返回空白字段错误时误返回 `500` 的缺陷（正确映射为 `400 BadRequest`）。
   - 在 `admin/system_config/routers_test.go` 与 `admin/template/routers_test.go` 补充受保护配置键拦截、`automation_public_url` 规范化、空白模板参数校验（400）及不存在资源修改/删除（404）用例。

### 验证结果

- `go test -race ./internal/apps/admin/system_config/... ./internal/apps/config/... ./internal/apps/admin/template/...` 全部通过（`config` 与 `template` 于未再改动的上一轮 `-race` 实跑通过，`system_config` 于最终编辑后实跑通过）。
- `golangci-lint run ./internal/apps/admin/system_config/... ./internal/apps/config/... ./internal/apps/admin/template/...` 0 issues。
- `make swagger`、`go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M11 运维诊断、更新与系统监控 (`admin-ops-and-updater`)

涉及路径：`internal/apps/admin/db_manage`、`internal/apps/admin/cache`、`internal/apps/admin/logs`、`internal/apps/admin/status`、`internal/apps/admin/updater`、`internal/apps/health`、`internal/integration/githubrelease`

### 发现的问题

1. **`internal/apps/admin/db_manage` 缺少逻辑分层、重复扫描代码且直接暴露底层 SQL/IO 错误**：
   - `routers.go` 单文件承载全部 DTO、数据库概览统计、表列表查询、表数据浏览扫描与任意 SQL 执行逻辑，缺少 `logics.go` 与 `errs.go`。
   - `scanTableRows` 与 `executeSQLQuery` 重复实现 `sql.Rows` 动态列绑定与扫描逻辑；SQLite 默认路径 `./data/openflare.db` 与 `admin/status` 及 `infra/persistence` 多处重复定义。
   - `ListDBTables`、`GetDBTableData` 等未做日志记录即把 `err.Error()` 原文吐给客户端；`GetDBTableData` 缺少 Swagger 注释，且包内无任何测试文件。

2. **`internal/apps/admin/cache` DTO 反向依赖、TTL=0 校验缺陷与错误原文泄漏**：
   - `updateCacheConfigRequest` 定义在 `routers.go` 并被 `logics.go` 反向引用。
   - `TTLMinutes` 字段使用非指针 `int64` + `binding:"required,min=0"`，导致传入合法值 `0`（禁用 TTL 过期，与 `diskcache.ReloadConfig` 的 `val >= 0` 语义不一致）时被 `validator` 拒绝。
   - `UpdateCacheConfig` / `ClearCache` 未通过 `pkg/logger` 记日志，且直接将底层存储/IO 错误原文写入 `AbortInternal`；包内无任何测试文件。

3. **`internal/apps/admin/logs` 逻辑混杂、用户回填逻辑重复与错误吞丢/透传**：
   - 缺少 `logics.go` 与 `errs.go`，过滤构造、用户档案回填、`GetLogsAnalytics` 聚合以及 WebSocket 推送全部耦合在 `routers.go`。
   - `enrichAccessLogsWithUsers` 与 `GetLogsAnalytics` 重复实现“收集 userID → `repository.ListUsersByIDs` → 回填 Username/Nickname”逻辑；非法 `start_time`/`end_time` 参数被静默忽略，底层查询失败直接拼接 `err.Error()` 返回 500 且未记日志。
   - `HandleLogWebSocket` 使用 `_ = json.Marshal(...)` 静默丢弃序列化错误；`GetLogs`、`GetAccessLogs`、`GetLogsAnalytics` 均无测试覆盖。

4. **`internal/apps/admin/status` 缺少逻辑层、混用标准库 `log.Printf` 与静默吞关闭错误**：
   - `routers.go` 与 `clickhouse.go` 将运行态采样、DB 概览查询、SQLite 一致性快照导出、`pg_dump` 进程执行及日志库状态装配直接写在 Handler 中，缺少 `logics.go` 与 `errs.go`。
   - `exportPostgres` 使用标准库 `log.Printf` 代替 `pkg/logger`；`exportSQLite` 将 `os.Open`/`f.Stat` 原生 `err.Error()` 拼接进 500 响应，并对 `f.Close()` 错误使用 `_ = closeErr` 静默忽略；`GetSystemStatus`、`GetDatabaseInfo`、`ExportDatabase` 缺少测试。

5. **`internal/apps/admin/updater` 状态码映射错乱、大锁阻塞并发与归档解包重复打开**：
   - `GetUpdateStatus` 将所有错误（含配置/无匹配版本等）全部按 500 返回且暴露 `err.Error()`；`ApplyUpdate` 将网络下载与解压等内部 500 故障全部按 `400 BadRequest` 返回并泄露底层路径/网络错误，缺少结构化 `apiError` 分类。
   - `prepareUpgrade` 在持有 `m.mu.Lock()` 期间执行网络下载和解压，导致并发请求长时间阻塞而非立即快速返回“升级进行中”；`findBinaryInTarGz` 与 `extractTarGz`（以及 `zip` 对应函数）分别两次打开同一压缩包，且候选二进制挑选与安全写盘逻辑重复。
   - `ApplyUpdate` Handler 仍持有 `util.Go` + `time.Sleep` 重启调度；测试未覆盖 HTTP 状态码映射、并发冲突与压缩包路径穿越防护。

6. **`internal/integration/githubrelease` 轻量冗余分支**：
   - 包本身安全边界与测试已较完善，仅 `IsRetryable` 中 `StatusCode == 0` 与 `StatusCode < http.StatusBadRequest` 两分支逻辑完全一致，可合并消除冗余。

### 修复与治理措施

1. **提取统一逻辑层与结构化错误映射（`db_manage`、`cache`、`logs`、`status`、`updater`）**：
   - 为各包补齐 `errs.go`（`apiError` + `abort*Error`）与 `logics.go`，彻底剥离 Handler 中的业务查询、过滤、导出、解包、并发锁及日志记录职责，消除反向 DTO 依赖与底层错误原文直传客户端问题。
   - 在 `internal/infra/persistence/postgres.go` 提炼共享辅助函数 `SQLitePath()`，供 `initSQLite`、`admin/db_manage` 与 `admin/status` 统一读取，消除 `./data/openflare.db` 多处硬编码。

2. **`internal/apps/admin/db_manage` 与 `internal/apps/admin/cache` 修复**：
   - `db_manage`：合并 `scanTableRows` 与 `executeSQLQuery` 重复扫描循环为共享 `scanDynamicRows(rows, maxStringLen)` 并补充 `rows.Err()` 检查；为 `GetDBTableData` 补充 Swagger 注释；新增 `routers_test.go` 覆盖概览、表清单、分页截断、SQL 查询/变更及错误边界。
   - `cache`：将 `updateCacheConfigRequest` 迁回 `logics.go`，将 `TTLMinutes` 改为 `*int64` 解决传入 `0`（不限期）被 `required` 误拦的缺陷，暴露类型别名 `Status = diskcache.Status`，并抽象可注入 `getDiskCache` 以便 `routers_test.go` 在 `t.TempDir()` 下验证热更新与清理，不污染源码工作区。

3. **`internal/apps/admin/logs` 与 `internal/apps/admin/status` 修复**：
   - `logs`：修复 `parsePositiveInt` 对负数返回 `nil` 错误的真实缺陷；抽取共享用户档案回填 helper `loadUserProfiles` 供访问日志列表与 `GetLogsAnalytics` 复用；对 `start_time`/`end_time` 非法格式返回 400；为 `GlobalRingBuffer` 增加判空保护并替换 WebSocket 序列化静默丢错；新增 `routers_test.go` 覆盖系统日志分页、访问日志过滤富化及聚合分析。
   - `status`：将 `GetLogDatabaseStatus` Handler 收拢至 `routers.go`（`clickhouse.go` 保持纯日志库状态与批写统计域逻辑），`exportPostgres` 改用 `pkg/logger.ErrorF` 替代标准库 `log.Printf`，`exportSQLite` 收拢为 `sqliteExportHandle` 并显式记录文件关闭错误；新增 `routers_test.go` 验证系统指标、数据库信息与 SQLite 一致性二进制导出。

4. **`internal/apps/admin/updater` 与 `githubrelease` 修复**：
   - `updater`：按语义准确映射 `400`（无效仓库/无兼容版/开发版/Windows/已最新）、`409`（升级任务进行中）与 `500`（上游/网络/IO 故障安全提示）；将 `prepareUpgrade` 改用短锁 `tryStartUpgrade()`，并发请求即时返回 `409 Conflict` 而非阻塞等待网络下载；提取 `archiveExtension`、`selectBinaryCandidate`、`writeStagedBinary` 消除归档检索与写盘重复，并使 `.zip` 仅打开一次；将延迟重启调度收拢至 `scheduleRestart` 并通过 `context.WithoutCancel(ctx)` 透传上下文。
   - `githubrelease`：合并 `IsRetryable` 中完全重复的低状态码分支。

### 验证结果

- `go test -count=1 -race ./internal/apps/admin/db_manage/... ./internal/apps/admin/cache/... ./internal/apps/admin/logs/... ./internal/apps/admin/status/... ./internal/apps/admin/updater/... ./internal/apps/health/... ./internal/integration/githubrelease/...` 全部通过（注：`admin/health` 无独立测试文件）。
- `golangci-lint run ./internal/infra/persistence/... ./internal/integration/githubrelease/... ./internal/apps/admin/db_manage/... ./internal/apps/admin/cache/... ./internal/apps/admin/logs/... ./internal/apps/admin/status/... ./internal/apps/admin/updater/... ./internal/apps/health/...` 0 issues。
- `make swagger`（同步更新 `api/swagger` 文档）、`go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 全部通过。

## M12 通知推送引擎 (`push-notification`)

涉及路径：`internal/apps/admin/push`、`internal/apps/admin/push/custom_events`

### 发现的问题

1. **`channels.go` 与 `routers.go` 职责越界且缺少统一错误边界**：
   - `channels.go` 同时承担 HTTP Handler、Swagger 注释、DTO 定义、`pkgpush.Config` 组装、`renderCustomPayload`/`escapeJSONString` 模板渲染与入队逻辑。
   - `routers.go` 内直接包含 `TestPush` 业务编排（`GetPusher`、`ValidateConfig`、SMTP 兜底、`Pusher.Send`）、`SyncEvents`/`findBuiltInEvent` 与分页查询解析；所有 Handler 直接将 `err.Error()` 原文传入 `AbortInternal`/`AbortBadRequest` 且缺少 `pkg/logger` 错误日志记录与统一的 `errs.go` 映射。
   - `UpdateChannel`/`DeleteChannel`/`UpdateEvent`/`DeleteEvent`/`ToggleEvent` 使用原始 `strconv.ParseUint` 未校验 `id == 0`。

2. **通道载荷组装与 SMTP 兜底逻辑多处重复**：
   - `channels.go` 的 `TestChannel` 与 `events.go` 的 `enqueueSingleCustomPushChannelTask` 完整重复了按 `channelLark`、`channelEmail`、`channelTelegram`、`default(custom)` 构建 `pkgpush.Config`、渲染模板及组装 `SendPayload` 的逻辑。
   - `logics.go` 中 `applySMTPFallbackToPushConfig` 与 `resolveSMTPConfig` 各自独立实现 `SMTPHost:SMTPPort`（默认 `587`）、用户名/密码兜底逻辑；`events.go` 中的 `enqueuePushTask` 硬编码 `"send_notification"` 字符串而非复用 `TaskTypeSendNotification` 常量，且 `buildMessage` 的第二返回值未被任何调用方消费。

3. **违背 `init()` 禁用规范与并发注册幂等缺失**：
   - `channels_definition.go` 使用包级 `init()` 向可变全局 map 注册固定内置通道定义。
   - `push_test.go` 违反 `AGENTS.md`（测试不得依赖 `init()` 注册推送事件），在包级 `init()` 中注入硬编码中文 `adminLoginEvent` 污染 `BuiltInEvents`。
   - `RegisterBuiltInEvent` 直接 `append` 而未按 `Key` 去重与加锁，重复注册会产生重复内置事件记录。

4. **异步测试依赖脆弱 `time.Sleep` 与不安全断言**：
   - `push_test.go`（多处 `time.Sleep(50ms)`）与 `custom_events/admin_login_test.go`（`time.Sleep(100ms)`）依赖固定休眠等待异步触发结束，且存在忽略 `json.Unmarshal` 错误、直接强制类型断言 `float64` ID 的隐患。

### 修复与治理措施

1. **彻底拆分 Handler 与 Logic 层及统一错误边界**：
   - 新增 `errs.go`（`apiError`、`mapNotFoundOrInternal`、`abortPushError`），将全部通道/事件查询、校验、`TestPush`、`TestChannel` 编排与历史分页从 `channels.go` 与 `routers.go` 迁至 `logics.go`。
   - Handler 层复用 `httpx.BindJSON` 与 `httpx.PositiveUint64Param` 拦截 `id <= 0` 与非法参数，消除 `//nolint:unused` 哑响应类型与底层 DB/IO 错误原文透传，并补充完整 Swagger 状态注解。

2. **消除通道组装与 SMTP 兜底重复**：
   - 提炼共享辅助函数 `buildChannelSendPayload`，统一 `events.go`（`enqueueSingleCustomPushChannelTask`）与 `logics.go`（`testPushChannel`）的通道载荷构建与自定义 Webhook 渲染逻辑，并用 `strings.NewReplacer` 优化 `renderCustomPayload`。
   - 合并 `applySMTPFallbackToPushConfig` 与 `resolveSMTPConfig` 为单一的 `resolveSMTPFields`，补充非 `ErrRecordNotFound` 配置读错日志警告；在 `enqueuePushTask` 改用常量 `TaskTypeSendNotification` 并精简 `buildMessage` 未使用返回值。

3. **消除 `init()` 注册副作用并保障注册并发幂等**：
   - 移除 `channels_definition.go` 中的 `func init()`，改为声明式初始化默认通道映射；移除 `push_test.go` 中的 `func init()`，在 `setupPushTest` 中显式保存/恢复 `BuiltInEvents` 并测试态注册。
   - 为 `BuiltInEvents` 增加互斥锁保护与 `RegisterBuiltInEvent` 按 `meta.Key` 幂等覆盖更新能力。

4. **消除异步测试休眠并补齐边界用例**：
   - 为 `EventTrigger` 增加 `sync.WaitGroup` 与 `DefaultTrigger.Wait()`，将 `push_test.go` 与 `custom_events/admin_login_test.go` 中的全部固定 `time.Sleep` 替换为确定性同步等待。
   - 修复 `push_test.go` 中的 `float64` 强制类型断言与被吞 JSON 错误，并补充 ID=0、404 资源不存在、非法模板 JSON 等边界验证测试。

### 验证结果

- `go test -count=1 -race ./internal/apps/admin/push/... ./internal/platform/bootstrap/...` 全部通过。
- `golangci-lint run ./internal/apps/admin/push/...` 0 issues。
- `make swagger`（同步更新 `api/swagger`）、`go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M13 文件上传与资源统计 (`upload-and-assets`)

涉及路径：`internal/apps/upload`、`internal/repository/upload.go`

### 发现的问题

1. **大量死代码与内部实现泄漏 (Architectural Erosion / Leaky Abstraction)**
   - **死代码与残留文件**：`utils.go` 中的 `ValidateS3Key`（连同 `MaxS3KeyLength`、`ErrS3Key*`）、`constants.go` 的 `UploadDirPerm`/`UploadFilePerm`、`errs.go` 的 `ErrFileValidationFailed`/`ErrQueryFileCountFailed`、`ingest.go` 的 `FindByHash`、`access.go` 的 `ActiveUploadHash`、`stats_counter.go` 的 `RecordUploadStatsAdd`、`helpers.go` 的单行包装 `uploadstorageReadOnly` 以及 `internal/repository/upload.go` 中的 `SoftDeleteUpload`/`CreateUpload`/`UploadQuery` 全库无任何调用方。
   - **过度导出与规范违背**：大量仅包内使用的辅助函数与错误文案被公开导出（`GetUploadRecordByID`、`ServeUpload`、`CheckFileAccessPermission`、`EnsureCompressedImageCache`、`ImageCompressionCacheKey`、`ReadOnly`、`OpenStoredObject`、`LoadMigrationAccessState`、`ResetMigrationAccessCache`、`LatestMigrationExecution`、`ParseMigrationTargetConfig`、`NormalizeMigrationPayload`、`ApplyUploadStats*`、`GetFileCategory`、`Categories`、`IsImageExtension` 等）；`errs.go` 使用 28 个导出 PascalCase `Err*` 常量违背 camelCase 错误常量规范，并混用错误文案、格式化模板与 sentinel 错误。
   - **微小文件碎片化**：`object.go`（26 行）、`storage_ops.go`（31 行）、`access.go`（51 行）、`media.go`（34 行）、`category.go`（47 行）、`utils.go`（73 行）、`migration.go`（81 行）、`helpers.go`（204 行）拆得过碎且职责重叠（如图片类型判断在 `category.go`、`file_server.go`、`routers.go` 重复 3 次）。

2. **Handler 过重、DTO 错位与错误边界失范 (Shotgun Surgery / Architectural Erosion)**
   - **`routers.go`**：`UploadFile` 直接在 Handler 中承担文件读取、SHA-256 计算、MIME 探测、图片内容校验、保留类型拦截、`access_mode`/`metadata` 解析和 `Ingest` 调用，且使用脆弱的 `err.Error() == ErrUnsupportedFormat` / `ErrSaveFileFailed` 字符串比较；`DownloadFile` 与 `BatchDownloadFiles` 在 Handler 中解析 ID、检查权限、处理 ZIP 条目名冲突与流式写出。所有 `currUser` 提取均未判空（缺失鉴权中间件时直接 panic）；DB/存储失败未打 `logger` 日志且误返回 `400 BadRequest`（与 Swagger `@Failure 500` 矛盾）。
   - **`file_management.go` 与 `stats.go`**：`GetDistinctUploadTypes` 与 `GetFileStats` 直接向客户端暴露底层 `err.Error()`（`GetFileStats` 还将 DB 错误误映射为 400）；`ListFiles`/`ListMyFiles` 与 `DeleteFile`/`DeleteMyFile` 重复分页归一化、`ReadOnly` 前置检查、手写 `strconv.ParseUint`（未拦截 `id == 0`）与错误映射；`stats.go` 将 70 行聚合与趋势填零逻辑直接写在 Gin Handler 中；`file_management.go` 与 `routers.go` 保留请求/响应 DTO 而 `logics.go` 仅充当单行透传包装器。
   - **`file_server.go`**：`ServeFileByID` 强耦合 `*gin.Context` 完成 ID 解析、权限校验和日志缺失的 500/404 处理；`ServeUpload` 使用冗余 `switch category` + `fallthrough` + 相同 `default` 分支；`EnsureCompressedImageCache` 硬编码依赖 `diskcache.GetGlobalCache()`，导致测试无法隔离缓存目录。

3. **缓存失效缺失、双份 TTLCache 重复与事务/并发缺陷 (Change Coupling / Accidental Complexity)**
   - **更新元数据未失效缓存 (`logics.go`)**：`updateOwnedUpload` 更新 `file_name` 或 `access_mode` 后未调用 `InvalidateUploadMetaCache`，导致将文件从公开改为私有（或改名）后 `/f/:id` 与下载接口继续读取 RAM/Redis 中的旧权限与旧文件名。
   - **迁移缺失文件清理事务分裂且漏失缓存失效 (`storage_migration.go` + `repository/upload.go`)**：`markMissingMigrationObjectDeleted` 在一个事务标记删除后，循环在独立事务中调用 `RecordUploadStatsRemove`（而非同事务 `RemoveLockedTx`），且完全遗漏 `InvalidateUploadMetaCache`；`UpdateActiveUploadsFilePath` 更新路径后也未失效缓存。
   - **TTLCache 重复与惰性 Redis `sync.Once` 陷阱 (`access_cache.go` + `access_state.go`)**：两者重复实现相同的 `sync.RWMutex` + `valid` + `checkedAt` + `AccessCacheTTL` 缓存逻辑；`ensureAccessCacheListener` 在 `db.Redis == nil` 时仍会消费 `accessCacheOnce`，导致 Redis 晚就绪或测试场景下订阅永不启动，且缺少 `StopAccessCacheListener` 关闭后台协程；`meta_cache.go`、`access_cache.go` 与 `helpers.go` 多处对 Redis Set/Del/Publish 及清理删除失败使用 `_ = ...` 静默丢错而无日志。

4. **测试目录污染与弱/缺失用例 (Test Audit)**
   - `file_server_test.go`（`TestImageCompression`）与 `tasks_test.go`（`TestWarmImageCacheHandlerExecute`）直接调用 `diskcache.GetGlobalCache()`，运行测试会在源码目录 `internal/apps/upload/uploads/diskcache` 下生成临时文件（违反 `t.TempDir()` 硬性约束）。
   - `tasks_test.go` 含仅校验接口实现和空库文案的弱测试；`access_cache_test.go` 直接篡改包内锁字段且 `TestLoadMigrationAccessStateCachesResult` 未真实验证缓存失效/只读态切换；缺少 `UploadFile`、`DownloadFile`、`BatchDownloadFiles`、`DeleteFile`、`UpdateMyFile` 边界/500 脱敏/缓存失效以及 `ServeFileByID` 私有文件权限/304/无效 ID 等核心行为测试。

### 修复与治理措施

1. **清理死代码、合并碎片文件并收拢导出面 (`internal/apps/upload`、`internal/repository/upload.go`)**
   - 删除全库无调用方的死代码与残留实现：`ValidateS3Key`（`utils.go`）、`MaxS3KeyLength`/`UploadDirPerm`/`UploadFilePerm`、`ErrS3Key*`/`ErrFileValidationFailed`/`ErrQueryFileCountFailed`、`FindByHash`、`ActiveUploadHash`、`RecordUploadStatsAdd`、`uploadstorageReadOnly` 以及 `internal/repository/upload.go` 中违反防线的 `SoftDeleteUpload`/`CreateUpload`/`UploadQuery`。
   - 合并 7 个碎片文件消除职责重叠：`object.go` 合并至 `types.go`、`storage_ops.go` 合并至 `access.go`、`utils.go` 与 `category.go` 合并至 `media.go`（统一 `isImageFile` 判别逻辑）、`helpers.go` 合并至 `ingest.go`（抽出 `buildUploadRecord` 消除新建与去重记录拼装重复）、`access_state.go` 合并至 `access_cache.go`、`migration.go` 合并至 `storage_migration.go`；将仅包内使用的辅助函数、DTO 与错误文案常量（保留 `ErrUnsupportedFormat`、`ErrIngestForbidden`、`ErrReservedUploadType`、`ErrIngestStorageReadOnly` 契约）收拢为未导出符号。

2. **重构 Handler / Logic / Error 分层边界 (`errs.go`、`logics.go`、`routers.go`、`file_management.go`、`stats.go`、`file_server.go`)**
   - 新增结构化 `apiError` 与 `abortUploadError`（`errs.go`），将上传流处理与校验（`processMultipartUpload`）、下载准备（`resolveUploadForServe` / `resolveDownloadFileName`）、批量 ZIP 条目编排（`prepareBatchDownloadEntries` / `resolveUniqueArchiveEntryName`）、文件分页筛选/更新/删除、`listDistinctUploadTypes` 及统计聚合（`loadUploadStatsSummary` / `aggregateUploadStats`）完整沉入 `logics.go` 与 `stats.go`（纯 `context.Context` 接口，权限判定通过延迟 `resolveViewer` 回调隔离 `*gin.Context` 并保留公开白名单零查询快路径）。
   - Handler 层复用 `httpx.PositiveUint64Param`、`httpx.BindJSON` 与 `requireCurrentUser` 空用户防护，消除 `err.Error() == ...` 脆弱字符串比对、RAW SQL 错误暴露（`GetDistinctUploadTypes`、`GetFileStats`）与 DB 失败误映射为 400 问题，并同步补全 Swagger 注解；简化 `serveUpload` 移除冗余 `switch category` + `fallthrough` 分支，为 `getImageDiskCache` 增加可注入测试入口并补齐存储对象打开与 ZIP 流关闭日志。

3. **修复缓存失效漏失、合并双份 TTLCache 并保证迁移删除原子性 (`access_cache.go`、`meta_cache.go`、`remove.go`、`storage_migration.go`)**
   - 修复 `updateOwnedUpload` 更新 `file_name` 或 `access_mode` 后遗漏 `InvalidateUploadMetaCache` 导致的权限/文件名脏读缺陷，并将 `readOnly` 只读维护检查统一收拢至 `remove` 与 `updateOwnedUpload` 域边界内部。
   - 修复 `storage_migration.go` 中 `markMissingMigrationObjectDeleted` 分裂事务扣减统计且漏清缓存的缺陷：在 `repository.upload.go` 新增 `ListActiveUploadsByFilePathForUpdateTx` 并让 `UpdateActiveUploadsFilePath` 返回变更 ID 列表，使缺失文件清理在单事务内通过 `RemoveLockedTx` 原子扣减统计并联动 `InvalidateUploadMetaCache`，迁移重命名路径后同步失效元数据缓存；提炼 `acquireMigrationLock` 与 `verifyMigratedObjectHash` 降低 `MigrationHandler` 复杂度。
   - 在 `access_cache.go` 抽出泛型 `ttlSnapshotCache[T]` 合并白名单与迁移态两套重复缓存；修复 `ensureAccessCacheListener` 在 `db.Redis == nil` 时提前消耗 `sync.Once` 的缺陷并补充 `StopAccessCacheListener()` 安全停机；为 `meta_cache.go`、`access_cache.go` 与 `ingest.go` 的 Redis/清理错误补充 `logger.WarnF` 可观测日志。

4. **测试治理**
   - 将 `file_server_test.go`（`TestImageCompression`）与 `tasks_test.go`（`TestWarmImageCacheHandlerExecute`）的磁盘缓存切换为 `diskcache.New(t.TempDir())`，彻底清除源码树 `internal/apps/upload/uploads` 目录污染；清理 `tasks_test.go` 中仅测接口实现与空库文案的弱测试，在 `meta_cache_test.go` 注册 `StopAccessCacheListener()` 清理。
   - 新增/强化测试覆盖：惰性挂接 Redis 后的 Pub/Sub 访问缓存失效与活动迁移任务只读态校验（`access_cache_test.go`）、更新 `access_mode` 即时失效 `/f/:id` 权限缓存与私有文件权限/304/404/非法 ID（`file_server_test.go`）、缺失源文件迁移原子删库+清统计+失效缓存（`storage_migration_task_test.go`）、`GetDistinctUploadTypes`/`GetFileStats` DB 异常 500 脱敏（`file_management_test.go`）以及 `UploadFile`/批量下载/只读 409/0 ID 拦截边界（`routers_test.go`）。

### 验证结果

- `go test -count=1 -race ./internal/apps/upload/... ./internal/apps/openflare/pages/... ./internal/apps/admin/system_config/... ./internal/apps/admin/task/... ./internal/repository/... ./internal/platform/bootstrap/... ./tests/integration/...` 全部通过（且校验 `internal/apps/upload/uploads` 未再生成）。
- `golangci-lint run ./internal/apps/upload/... ./internal/repository/...` 0 issues。
- `make swagger`（同步更新 `api/swagger`）、`go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 通过。

## M14 站点、路由、源站与边缘配置编译 (`zone-routing-and-edgeconfig`)

涉及路径：`internal/apps/openflare/zone`、`origin`、`proxy_route`、`performance`、`pow`、`option`、`config_version`、`internal/openflare/{edgeconfig,performance,routeidentity}`

### 发现的问题

1. **HTTP 错误映射与日志边界失真（Leaky Abstraction / Silent DB Errors）**
   - `zone/routers.go` `abort` 仅识别 `gorm.ErrRecordNotFound`（404）与 `errDomainExists` 字符串（409），其余数据库或校验错误统一走 `AbortBadRequest(c, err.Error())` 且未记录日志；同时 `zone/logics.go` 中 `Update`/`UpdateDomain` 使用 `errors.New(...)` 而非已导出的 `ErrInvalidZoneRoot`、`ErrDomainExists`、`ErrDomainOutsideZone`、`ErrCertificateNotFound` 哨兵错误。
   - `origin/routers.go` 与 `proxy_route/routers.go` 仅调用 `httpx.AbortNotFoundIfMissing`，导致冲突错误（409）与底层 DB 错误（500）被全部映射为 400 并直接把原始驱动错误返回给客户端。
   - `proxy_route/direct_site.go` 的 `CreateDirectSite` 通过 `switch err.Error()` 匹配文本区分 `ErrSiteConflict`、`gorm.ErrRecordNotFound` 与 `ErrInvalidDirectSite`，脆弱且受文案变动影响。
   - `option/routers.go` 全量走 `httpx.AbortBadRequestOnError`，未区分用户输入校验失败（400）与配置库/加密/同步失败（500 + `logger.ErrorF`）；`option/logics.go` 中 `getStatus` 静默丢弃 4 个配置查询错误（`_ =`），`validate.go` 中 `validateOptionWithState` 丢弃已存密钥读取错误，且 `errOptionInitFailed` 为死常量。

2. **跨模块逻辑重复与表检查泄漏（Duplication & Leaky Abstraction）**
   - `origin/helpers.go` 与 `proxy_route/helpers.go` 各自重复实现一套源站地址规范化、校验、`JoinHostPort` 与唯一约束检测逻辑；两者完全属于共享领域包 `internal/openflare/routeidentity`。
   - `proxy_route/helpers.go` 与 `config_version/helpers.go` 各自重复实现 upstream/tunnel/cache/custom_headers 的解析与规范化逻辑；`config_version/snapshot.go` 重复定义了与 `edgeconfig` 完全一致的 `WAFIPGroup`、`WAFBinding`、`WAFWhitelistEntry` 结构体。
   - `origin/logics.go` 在应用层主动调用 `repository.HasProxyRoutesTable(ctx)`（而 `repository/openflare_origin.go` 内部已做表存在性兜底）；`proxy_route/helpers.go` 包含 `lookupTLSCertificateByID` / `lookupTunnelByID` / `lookupPagesProjectByID` 三枚单行包装与冗余 `normalizeCachePolicy` 分支。

3. **逻辑缺陷、全表扫描与 N+1 查询（Correctness & Performance）**
   - `proxy_route/logics.go` 的 `notifyAffectedTunnels` 在循环内先于 `prevID == nextID` 去重判断调用 `IncrementTunnelConfigRevision` 与 `websocket.NotifyTunnelChanged`，导致修改同隧道路由时重复递增版本号并发送两次变更通知，且静默忽略 `IncrementTunnelConfigRevision` 错误。
   - `proxy_route/helpers.go` 的 `validateProxyRouteSiteNameUniqueness` 拉取 `repository.ListProxyRoutes(ctx)` 全表在内存遍历判重，而非下沉到 repository 索引条件查询；`populateProxyRouteFields` 接收 13 个位置参数；`errs.go` 中 `errProxyRouteDomainExists` 为未使用死常量。
   - `config_version/snapshot.go` 的 `listWAFIPGroupsByIDs` 在循环中逐个调用 `GetOpenFlareWAFIPGroupByID` 形成 N+1 查询，而 `repository` 已存在批量方法 `ListOpenFlareWAFIPGroupsByIDs`。
   - `performance/routers.go` 的 `DeleteHandler` 直接绕过 `logics.go` 调用 `repository.DeletePerformancePolicy` 与 `websocket.NotifyAgentConfigChanged`，且手写 `parsePolicyID` 重复了 `httpx.IDParam`。
   - `option/logics.go` 中 `syncUptimeKuma` 为多余单行包装，`validateUptimeKumaRetry` 与 `validateNonNegativeIntegerOption` 逻辑重复。

4. **测试覆盖缺口**
   - 缺少针对 `zone`/`origin`/`proxy_route`/`option`/`performance` HTTP Handler 错误边界（400/404/409/500 DB 故障脱敏）的测试、`notifyAffectedTunnels` 同隧道去重测试，以及 `origin/logics_test.go` 未完整验证 `ProxyRoute` 引用删除冲突场景。

### 修复与治理措施

1. **统一共享领域原语与仓储约束工具 (`routeidentity`、`edgeconfig`、`repository`)**
   - 在 `internal/openflare/routeidentity/origin.go` 新增 `NormalizeOriginAddress`、`ValidateOriginAddress`、`JoinOriginHostPort` 与哨兵错误 `ErrOriginAddressRequired`/`ErrOriginAddressInvalid`，收敛 `origin` 与 `proxy_route` 两套重复的源站地址校验/格式化实现。
   - 在 `internal/openflare/edgeconfig/normalize.go` 收拢 `NormalizeUpstreamType`、`NormalizeTunnelTargetProtocol`、`DecodeStoredCacheRules`、`DecodeStoredUpstreams`/`DedupeUpstreams` 与 `DecodeStoredCustomHeaders`，供 `proxy_route` 与 `config_version` 共享；在 `config_version/snapshot.go` 直接复用 `edgeconfig.WAFIPGroup`、`edgeconfig.WAFBinding` 与 `edgeconfig.CustomHeader`，删去重复本地类型定义。
   - 在 `internal/repository/errs.go` 提供 `IsUniqueConstraintError`（覆盖 `gorm.ErrDuplicatedKey` 与 unique 约束文本），收拢 `zone`、`origin`、`proxy_route` 重复判重；在 `repository/openflare_zone.go` 使 `ListZoneDomainsByIDs` 返回显式哨兵 `ErrZoneDomainNotFound`；在 `repository/openflare_proxy_route.go` 新增 `ExistsProxyRouteBySiteName` 替代应用层全表扫描；在 `repository/openflare_origin.go` 的 `ListProxyRoutesByOriginIDAscTx` 内部兜底表存在性检查，移除 `origin/logics.go` 对 `HasProxyRoutesTable` 的泄漏调用。

2. **重构 HTTP 错误语义与日志边界 (`zone`、`origin`、`proxy_route`、`option`、`performance`)**
   - 为 `zone`、`origin`、`proxy_route` 与 `option` 补全基于 `apiError`（带 `nil` 包装防护）与哨兵错误的分类体系，准确区分 `400 Bad Request`、`404 Not Found`、`409 Conflict` 与 `500 Internal Server Error`（`logger.ErrorF` 记录实错并返回静态脱敏文案），并同步补全 Swagger `@Failure` 注解与 `make swagger` 文档。
   - 统一 `zone` 中 `Update`/`UpdateDomain`/`CreateDomain` 复用 `validateZoneRootDomain` 与 `validateZoneDomainInput`，返回导出哨兵 `ErrInvalidZoneRoot`、`ErrDomainExists`、`ErrDomainOutsideZone`、`ErrCertificateNotFound`，保持与 `automation` 错误映射一致。
   - 重构 `proxy_route/direct_site.go` `CreateDirectSite` 摆脱脆弱的 `err.Error()` 字符串匹配，改为按 `apiError` 状态码分类；清理 `proxy_route/helpers.go` 单行 `lookup*` 包装、`normalizeCachePolicy` 冗余分支、死常量 `errProxyRouteDomainExists`，并改进 `site_settings.go` `validateSettingsTLS` 消除闭包侧通道 `lookupErr`。
   - 重构 `option/logics.go` 与 `validate.go`：`getStatus` 移除对系统配置读取错误的 `_ =` 静默丢弃（记录 `WarnF` 降级日志），`buildOptionValidationState` 与 `validateUptimeKumaEnabled` 显式上抛非 NotFound 的 DB 故障，合并 `validateUptimeKumaRetry` 到 `validateNonNegativeIntegerOption`，移除死常量 `errOptionInitFailed` 与单行 `syncUptimeKuma` 包装，`lookupGeoIP` 预校验输入映射为 400。
   - 在 `performance` 中将删除与节点变更通知收敛为 `logics.deletePolicy(ctx, id)`，并将 `routers.go` 手写 `parsePolicyID` 替换为 `httpx.IDParam(c)`。

3. **修复并发去重、全表扫描与 N+1 查询缺陷**
   - 修复 `proxy_route/logics.go` `notifyAffectedTunnels` 在循环内先于 `prevID == nextID` 判断执行通知导致的同隧道版本双倍自增与双份推送缺陷，补充 `IncrementTunnelConfigRevision` 失败 `WarnF` 日志；引入 `resolvedRouteFields` 结构体收拢 `populateProxyRouteFields` 的 13 个位置参数。
   - 将 `proxy_route` 站点名唯一性校验从 `ListProxyRoutes` 全表拉取改为 `ExistsProxyRouteBySiteName` 条件计数查询；将 `config_version/snapshot.go` `buildSnapshotWAFIPGroups` 的 `listWAFIPGroupsByIDs` N+1 逐条查询切换为 `repository.ListOpenFlareWAFIPGroupsByIDs` 批量加载。

4. **测试治理与回归补强**
   - 新增共享契约测试 `routeidentity/origin_test.go` 与 `edgeconfig/normalize_test.go`。
   - 新增 `zone/routers_test.go`、`origin/routers_test.go`、`proxy_route/routers_test.go`、`performance/routers_test.go` 与 `option/routers_test.go`，覆盖 400/404/409/500 DB 故障脱敏、源站地址变更级联更新关联路由、`notifyAffectedTunnels` 同隧道单次递增去重、`CreateDirectSite` 分类与 DB 异常穿透、Performance 默认策略删除冲突（409）及 Option 受保护配置/Uptime Kuma 密钥/空指针防护回归。

### 验证结果

- `golangci-lint run ./internal/apps/openflare/zone/... ./internal/apps/openflare/origin/... ./internal/apps/openflare/proxy_route/... ./internal/apps/openflare/performance/... ./internal/apps/openflare/pow/... ./internal/apps/openflare/option/... ./internal/apps/openflare/config_version/... ./internal/openflare/... ./internal/repository/...`：0 issues。
- `go test -count=1 -race ./internal/apps/openflare/zone/... ./internal/apps/openflare/origin/... ./internal/apps/openflare/proxy_route/... ./internal/apps/openflare/performance/... ./internal/apps/openflare/pow/... ./internal/apps/openflare/option/... ./internal/apps/openflare/config_version/... ./internal/openflare/... ./internal/apps/openflare/automation/... ./internal/apps/openflare/agent/... ./internal/apps/openflare/waf/... ./internal/apps/openflare/pages/... ./internal/repository/... ./tests/integration/...`：全部通过。
- `make swagger`、`go build -o /dev/null ./cmd/server` 与 `tools/lint/update_go_license.sh --check` 全部通过。

## M15 TLS 证书与 ACME 签发 (`tls-and-acme`)

涉及路径：`internal/apps/openflare/tls`、`internal/apps/openflare/tls/acme`

### 发现的问题

1. **HTTP 错误映射与 Swagger 注解失真 (`tls/routers.go`、`tls/errs.go`)**
   - 所有证书与 ACME 接口统一调用 `httpx.AbortNotFoundIfMissing`，将名称唯一键冲突（`409`）、状态前置校验冲突（非 ACME/非 upload/applying/被引用删除）与底层 DB/加解密失败（`500`）全部混为 `400` 响应且暴露原始 `err.Error()` 给客户端，同时缺失服务端 `logger.ErrorF` 日志。
   - `handleDNSAccountError` 将占用删除冲突（`errDNSAccountInUse`、`errDNSAccountUsedByDNS`）同样返回 `400` 而非 `409 Conflict`。
   - `tls/routers.go` 多处接口 Swagger 注释存在重复的 `// @Failure 404` 行并缺失 `@Failure 409`。

2. **异步签发错误静默丢弃、指针竞争隐患与错误遮蔽 (`tls/logics.go`、`tls/obtain.go`)**
   - `ApplyCertificate`、`UpdateACMECertificate` 与 `ConvertCertificateToACME` 启动后台 goroutine 时直接 `_ = obtainFn(...)` 静默吞掉错误，且 `ConvertCertificateToACME` 尾部回写失败同样通过 `_ = repository.SaveTLSCertificate(...)` 静默丢弃、无任何日志记录；三处异步触发逻辑与两套唯一约束映射存在重复。
   - `tls/obtain.go` 第 85–106 行存在 `err := persistAcmeAccountUpdates(...)` 局部变量遮蔽 `acme.ObtainSSL` 返回的 `err`，阅读与维护风险高。
   - `ApplyCertificate` 与 `UpdateACMECertificate` 直接将可变 `*model.TLSCertificate` 传入后台 goroutine 并行修改，依赖调用次序快照防竞争，应在投递后台执行时显式拷贝独立实例。

3. **跨层重复与历史死代码 (`tls/helpers.go`、`repository/openflare_tls.go`、`model/openflare_tls.go`)**
   - `tls/helpers.go` 的 `isUniqueConstraintError` 与仓储公共函数 `repository.IsUniqueConstraintError` 重复。
   - `repository/openflare_tls.go` 中的 `HasTLSProxyRoutesTable`、`ListTLSProxyRouteRefs` 与 `model.TLSProxyRouteRef` 为旧迁移遗留死代码，全库已无任何引用。

4. **测试覆盖缺口**
   - 缺少针对 `tls` 与 `dns-accounts` HTTP Handler 错误边界（导入缺文件 400、名称冲突 409、引用/占用冲突 409、DB/加密异常 500 脱敏）、异步回调错误/成功路径，以及 `obtainCertificate` 账号回写 + 签发失败状态落库与 `err` 非遮蔽行为的直接单元测试。

### 修复与治理措施

1. **统一 TLS 与 DNS 账号 HTTP 错误语义与日志边界 (`tls/errs.go`、`tls/routers.go`、`tls/logics.go`)**
   - 在 `tls/errs.go` 引入 `apiError`（带 `nil` 防护）、`badRequestError`、`badRequestWrap`、`conflictError` 与统一收口函数 `abortTLSError(c, err, notFoundMsg, fallbackMsg)`，复用给 `handleLogicError` 与 `handleDNSAccountError`。
   - 准确区分参数/PEM 校验错误（`400 Bad Request`）、资源不存在（`404 Not Found`）、唯一名称/引用/状态前置冲突（`409 Conflict`，覆盖名称冲突、证书被域名引用、非 ACME/非 upload/applying 状态操作以及 DNS 账号被证书或指向记录占用），并对数据库/加解密/IO 异常通过 `logger.ErrorF` 记一次实错后返回静态脱敏 `500` 文案。
   - 清理 `tls/routers.go` 中多处重复的 `@Failure 404` 注解并补全 `@Failure 409`，运行 `make swagger` 同步更新 `api/swagger/`。

2. **修复异步 ACME 签发吞错、指针共享竞争与错误遮蔽 (`tls/logics.go`、`tls/obtain.go`、`tls/obtain_helpers.go`)**
   - 在 `tls/logics.go` 提炼 `startAsyncCertificateObtain`（与唯一约束映射辅助 `mapCertSaveError`）：进入后台 goroutine 前对 `*model.TLSCertificate` 执行浅拷贝隔离返回快照与异步写入，通过 `logger.WarnF` 记录异步 `obtainFn` 与 `ConvertCertificateToACME` 尾部回写错误，消除三处 `_ = obtainFn(...)` 与 `_ = repository.SaveTLSCertificate(...)` 静默吞错。
   - 修复 `tls/obtain.go` `obtainCertificate` 中 `if err := persistAcmeAccountUpdates(...)` 对 `acme.ObtainSSL` 返回错误的遮蔽隐患，显式拆分为 `obtainErr` 与 `persistErr`。
   - 优化 `tls/obtain_helpers.go` `resolveAcmeAccount`：当 `cert.AcmeAccountID == 0` 时直接走默认账号，当 `cert.AcmeAccountID != 0` 时仅在 `gorm.ErrRecordNotFound` 下回退默认账号，防止底层 DB 故障静默切换账号。

3. **清除跨层重复与历史死代码 (`tls/helpers.go`、`model/openflare_tls.go`、`repository/openflare_tls.go`)**
   - 移除 `tls/helpers.go` 重复的 `isUniqueConstraintError`，统一复用 `repository.IsUniqueConstraintError`；`parseLeafCertificate` 返回 `badRequestError`/`badRequestWrap`。
   - 清理全仓无引用的遗留结构体与查询函数 `model.TLSProxyRouteRef`、`repository.HasTLSProxyRoutesTable` 及 `repository.ListTLSProxyRouteRefs`。

4. **测试治理**
   - 新增 `internal/apps/openflare/tls/routers_test.go`，覆盖导入缺文件/PEM 校验 `400`、名称冲突/引用冲突/非 ACME 与非 upload 状态 `409`、未找到 `404`、关闭 DB 后证书与 DNS 账号端点的 `500` 脱敏、`ConvertCertificateToACME` 异步成功转正回写，以及 `persistAcmeAccountUpdates` 账号持久化边界。

### 验证结果

- `golangci-lint run ./internal/apps/openflare/tls/... ./internal/model/... ./internal/repository/...`：0 issues。
- `go test -count=1 -race ./internal/apps/openflare/tls/... ./internal/apps/openflare/tasks/... ./internal/apps/openflare/config_version/... ./internal/apps/openflare/automation/... ./internal/repository/... ./internal/repository/logstore/... ./tests/integration/...`、`go test -count=1 ./internal/apps/openflare/node/...` 与 `go test -count=1 -race -run TestQuarantine ./internal/apps/openflare/node/...` 全部通过（注：`node` 包下 `TestNodePageIndexes` 因 20,000 行 SQLite 压测在 `-race` 下超时未跑完，已用无 `-race` 全量运行 `node` 及 `-race` 运行关联 TLS 轮换的 `TestQuarantine` 验证）。
- `make swagger`、`go build -o /dev/null ./cmd/server`、`tools/lint/update_go_license.sh --check` 与 `go run ./tools/codegen/generate-automation-catalog -check` 全部通过。

## M16 WAF 规则编排与攻击防护 (`waf-and-security`)

涉及路径：`internal/apps/openflare/waf`、`internal/repository/openflare_waf_request_whitelist.go`

### 发现的问题

1. **Router 旁路与删除 404 语义缺失（Architectural Erosion / Leaky Abstraction）**
   - `ListAttackGroupsHandler`（`attack_group_routers.go`）与 `ListRequestWhitelistHandler`、`DeleteRequestWhitelistHandler`（`request_whitelist_routers.go`）绕过逻辑层直接调用 `repository`。
   - `repository.DeleteOpenFlareWAFWhitelistEntry` 未检查 `RowsAffected == 0`，删除不存在的白名单记录时错误返回 `nil`（HTTP 200）而非 `gorm.ErrRecordNotFound`（HTTP 404）。

2. **错误映射混用、冲突语义缺失与不准确 404 文案（Accidental Complexity / 错误边界缺陷）**
   - `handleRuleError`（`rule_routers.go`）仅映射 `RuleValidationError`、`model.ErrWAFRuleRevisionConflict` 与 `gorm.ErrRecordNotFound`，不仅将 IP 分组、攻击分组、路由绑定、请求白名单的 `404` 统一误报为 `"WAF rule was not found"`，而且未映射 `repository.ErrAttackGroupReferenced`（导致删除仍被引用攻击分组走 `500` 兜底）以及被规则引用的 IP 分组删除冲突（目前混用 `RuleValidationError` 返回 `400` 而非 `409 Conflict`）。
   - `syncOpenFlareWAFIPGroup` 在 `group == nil` 时返回普通 `errors.New("IP group was not found")`，未能映射为 `404`。

3. **处理器局部重复辅助与 Swagger 注释漂移（Code Duplication / Spec Drift）**
   - `routers.go` 自行实现 `routeIDParam`，与共享 `httpx.NamedIDParam(c, "route_id")` 重复。
   - `routers.go` 多处接口重复声明两行 `@Failure 404`，且涉及资源冲突的修改/删除接口缺少 `@Failure 409` 文档。

4. **`logics.go` 职责膨胀（842 行）、泛化去重排序重复与死分支**
   - `logics.go` 混杂视图 DTO、站点规则绑定、默认规则组兜底、IP 分组 CRUD、IP 归一化与自动订阅配置解析（Lookback/格式校验），违背内聚分文件原则。
   - `graph_compile.go` 重复定义 `sortedUniqueStrings` 与 `sortedUniqueUints`，`logics.go` 另定义 `uniqueStrings`；可统一收敛为通用泛型函数。
   - `parseIPGroupAutoConfig` 存在死分支（`if subscriptionFormat == ""` 永远为假），且 `ExtIPs` JSON 解析错误被 `_ = json.Unmarshal(...)` 静默丢弃。

5. **定时同步静默吞错、冗余单行包装与隐晦转义缺少注释（Reliability / Readability）**
   - `SyncDueWAFIPGroups`（`ip_group_sync.go`）对单组同步失败仅 `continue` 静默跳过，既未记日志也未向上游暴露汇总错误；`recordIPGroupSyncFailure` 丢弃 `_ = repository.UpdateOpenFlareWAFIPGroupSyncResult` 错误；`syncIPGroupAutomatic` 同样静默丢弃 `ExtIPs` 反序列化错误。
   - `broadcastIPGroupToAgents` 仅是对 `websocket.NotifyAgentConfigChanged(ctx)` 的单行空壳包装。
   - `whitelistRegexEscapes` 的 `\\` -> `\\` 依赖 `strings.NewReplacer` 最长左匹配规则以防止破坏 `\b`/`\B`，缺少设计原因注释。

6. **测试覆盖缺口**
   - 缺少针对 `waf` HTTP 路由层错误边界与状态码映射（攻击分组/IP 分组/白名单/规则的 `400`、`404`、`409`、`500` DB 错误脱敏）、`DeleteOpenFlareWAFWhitelistEntry` 缺失 404 以及 `SyncDueWAFIPGroups` 部分失败可观测性/容错的系统测试。

### 修复与治理措施

1. **仓储层 404 与空 DB 防护**
   - `internal/repository/openflare_waf_request_whitelist.go`：`DeleteOpenFlareWAFWhitelistEntry` 在 `RowsAffected == 0` 时返回 `gorm.ErrRecordNotFound`，使删除不存在的白名单条目返回 `404`。
   - `internal/repository/openflare_origin.go` 与 `openflare_waf.go`：为 `HasProxyRoutesTable` 增加 `conn == nil` 防护，并将 `GetOpenFlareProxyRouteByID` 中的 `wafDB(ctx)` 检查前移到表存在性探测之前，消除 DB 不可用时的 nil 指针 panic 与误报 `404` 问题。

2. **Router 去耦合与统一错误边界**
   - 在 `attack_groups.go` 与 `request_whitelist.go` 增加 `ListAttackGroups`、`listWhitelistEntries`、`deleteWhitelistEntry`，移除 `attack_group_routers.go` 与 `request_whitelist_routers.go` 对 `repository` 的直接导入和绕过。
   - 在 `errs.go` 定义 `errIPGroupReferenced`，在 `rule_routers.go` 提炼 `handleWAFError(c, err, notFoundMessage)`，将 `model.ErrWAFRuleRevisionConflict`、`repository.ErrAttackGroupReferenced` 与 `errIPGroupReferenced` 统一映射为 `409 Conflict`，为规则/代理路由/IP 组/攻击分组/白名单提供准确的 `404` 提示与安全的 `500` 兜底日志（`WAF operation failed`）。
   - `syncOpenFlareWAFIPGroup` 对 `nil` 分组返回 `gorm.ErrRecordNotFound`。
   - `routers.go` 废弃重复局部函数 `routeIDParam`，改用共享 `httpx.NamedIDParam(c, "route_id")`；清除 6 处重复 `@Failure 404` Swagger 注解并在 `DeleteIPGroupHandler` 补齐 `@Failure 409`，运行 `make swagger` 同步 OpenAPI 文档。

3. **模块化拆分、泛型去重与同步可观测性**
   - 将 842 行巨石文件 `logics.go` 按职责内聚拆分为 `site_bindings.go`（站点绑定、DTO 与 `EnsureDefaultRuleGroup`）、`ip_groups.go`（IP 组 CRUD 与归一化）与 `ip_group_auto.go`（自动规则解析与 Lookback 校验），并将仅用于图校验的 PoW/Block 常量内聚迁回 `graph_validate.go`。
   - 在 `graph_compile.go` 定义通用泛型 `sortedUnique[T cmp.Ordered]`，统一替换 `sortedUniqueStrings`、`sortedUniqueUints` 与 `uniqueStrings`。
   - 删除 `buildIPGroup` 中死分支（`if subscriptionFormat == ""`）及 `broadcastIPGroupToAgents` 单行包装，提炼共享 `decodeIPGroupExtIPs` 并严格传播 `ExtIPs` 与 `json.Marshal` 错误。
   - 强化 `ip_group_sync.go`：`SyncDueWAFIPGroups` 对单组同步失败通过 `logger.WarnF` 记日志并用 `errors.Join` 汇总返回（不阻断后续分组同步）；`recordIPGroupSyncFailure` 记录持久化失败日志；为 `request_whitelist.go` 中 `whitelistRegexEscapes` 的左匹配顺序补充说明注释。

4. **测试治理**
   - 完善 `logics_test.go` 中的 `setupWAFTestDB` 表迁移，新增 `internal/apps/openflare/waf/routers_test.go`，覆盖白名单 CRUD 与删除 `404`、攻击分组 `404`/`409`（含 `ErrAttackGroupReferenced`）、IP 组 `404`/`409`/损坏 `ExtIPs` 报错、不可用 DB 下各端点 `500` 脱敏（顺带捕获并修复 `HasProxyRoutesTable` panic），以及 `SyncDueWAFIPGroups` 单组失败不阻塞后续分组且返回聚合错误的契约。

### 验证结果

- `golangci-lint run ./internal/apps/openflare/waf/... ./internal/repository/...`：0 issues。
- `go test -count=1 -race ./internal/apps/openflare/waf/... ./internal/apps/openflare/config_version/... ./internal/apps/openflare/automation/... ./internal/apps/openflare/tasks/... ./internal/repository/... ./internal/repository/logstore/... ./tests/integration/...`：全部通过。
- `make swagger`、`go build -o /dev/null ./cmd/server`、`tools/lint/update_go_license.sh --check` 与 `go run ./tools/codegen/generate-automation-catalog -check` 全部通过。

## M17 多云 DNS 账号与故障切换指向 (`dns-account-and-cloudflare`)

涉及路径：`internal/apps/openflare/dnsaccount`、`internal/apps/openflare/cloudflare`、`internal/openflare/dnsprovider`、`internal/repository/openflare_cloudflare.go`、`internal/repository/openflare_dns_account.go`

### 发现的问题

1. **错误边界泄漏内部异常与缺失状态校验（Architectural Erosion / Leaky Abstraction）**
   - `cloudflare/routers.go` 中的 `abortLogic` 将未命中 `gorm.ErrRecordNotFound` / `errMemberExists` / `errTaskDispatchFailed` 的所有错误均通过 `default: response.AbortBadRequest(c, err.Error())` 返回：导致数据库查询失败、GORM/SQLite 驱动报错等服务端运行时异常被直接暴露为 HTTP `400`，且未用 `pkg/logger` 记日志。
   - `SyncGroupHandler` 与 `SyncMemberHandler` 未校验分组/成员存在性（`SyncMemberHandler` 甚至丢弃路径中的 `groupID` 未校验归属），对不存在资源仍尝试入队；入队失败时也未记日志。
   - `cloudflare/routers.go` 多处 Handler 缺失 `@Failure 401` / `@Failure 404` / `@Failure 500` Swagger 注解。

2. **仓储层空 DB 防护缺失（Reliability）**
   - `internal/repository/openflare_cloudflare.go` 仅前 3 个连接方法检查 `conn == nil`，其余 20 余个方法均直接链式调用 `db.DB(ctx)`；`internal/repository/openflare_dns_account.go` 中的 `DNSAccountHasPointingRecords` 同理直接解引用 `db.DB(ctx)`，数据库不可用时会直接 panic。

3. **巨石文件膨胀、静默错误与样板重复（Accidental Complexity / Duplication）**
   - `cloudflare/logics.go`（1117 行）混杂全局连接凭证（Connection）、指向分组 CRUD 与 SmartDNS/TTL 策略（Groups）、成员管理与批量操作（Members）、节点健康检查与故障切换（Failover）四个子域，亟待按内聚职责拆文件。
   - `MoveMember` / `BatchMoveMembers` / `BatchRemoveMembers` 使用 `sourceGroup, _ := repository.GetCFPointingGroup(...)` 静默忽略数据库错误与源分组校验；`BatchMoveMembers` / `BatchRemoveMembers` 对批量持久化失败仅记日志不返回；`buildGroupItem` 静默忽略 `GetDNSPolicyByID` 非 NotFound 错误；`RemoveMember` / `DeleteGroup` 删除远端 DNS 记录失败后未记录原始错误日志；`SyncMemberTaskHandler.Execute` 存在 `_ = json.Unmarshal` 且与组/节点同步任务重复 `ValidatePayload` 逻辑。

4. **跨模块空指针防护与 `dnsprovider` 冗余包装（Leaky Abstraction）**
   - `dnsaccount.OpenAdapter` 与 `Route.Open` 缺少空指针检查。
   - `dnsprovider/cloudflare.go` 存在仅测试使用的 `ListARecords` / `CreateARecord` / `UpdateARecord` 冗余方法；`dnsprovider/challenge.go` 中 `CleanUp` 未校验 `sync.Map` 类型断言结果。

5. **测试覆盖缺口**
   - `internal/apps/openflare/dnsaccount` 缺少自身单元测试；`cloudflare` 缺少服务端异常 `500` 脱敏、同步接口 `404` 与跨组归属校验、空 DB 仓储安全返回等测试；`dnsprovider` 缺少凭证校验、`Challenge` 适配器回退与 `429 Retry-After` / API 错误解包测试。

### 修复与治理措施

1. **统一错误边界与入队存在性/归属校验**
   - 在 `cloudflare/errs.go` 定义显式语义错误类型 `validationError`、`conflictError` 与 `dispatchError`，并在 `cloudflare/routers.go` `abortLogic` 中收敛为 `400` / `409` / `404` / `500`：业务校验错误保留可读文案，未知数据库与系统异常统一通过 `logger.ErrorF` 记日志并对外脱敏为 `"Cloudflare operation failed"`，彻底杜绝将内部 DB/GORM 报错泄漏为 `400`。
   - 新增 `QueueGroupSync` 与 `QueueMemberSync`（`members.go`），在 `SyncGroupHandler` / `SyncMemberHandler` 入队前校验分组存在性及成员归属（跨组同步返回 `404` 消除 IDOR 隐患）；补全 `routers.go` 缺失的 `@Failure 401/404/500` Swagger 注释并重新生成 OpenAPI 文档。

2. **仓储层空 DB 防护**
   - 在 `internal/repository/openflare_cloudflare.go` 提取 `cfDB(ctx)` 为全文件所有查询/写入/事务方法提供统一 `errDatabaseNotInitialized` 防护；在 `internal/repository/openflare_dns_account.go` `DNSAccountHasPointingRecords` 增加 `conn == nil` 检查。

3. **巨石文件拆分、消除静默吞错与去重**
   - 将 1117 行 `cloudflare/logics.go` 拆分为 4 个高内聚子模块文件：`connection.go`（凭证与令牌校验，`resolveStoredAuthorization` 扁平化 `switch`）、`groups.go`（分组 CRUD、SmartDNS 委托与 TTL/节点策略）、`members.go`（成员 CRUD、批量操作与同步队列）及 `failover.go`（节点健康检测与主备/隔离切换）。
   - 修复 `MoveMember` / `BatchMoveMembers` / `BatchRemoveMembers` 对源分组静默丢弃错误问题及批量写入失败未传播的问题；在 `buildGroupItem` 传播 `GetDNSPolicyByID` 非 `NotFound` 数据库错误；在 `RemoveMember` / `DeleteGroup` 删除远端 DNS 失败时先用 `logger.ErrorF` 记详细根因再返回安全错误；在 `cloudflare/tasks.go` 提取泛型 `validateIDTaskPayload` 消除 3 个任务 `ValidatePayload` 样板，并补齐 `SyncMemberTaskHandler.Execute` 的 JSON 解码错误检查。

4. **`dnsaccount` / `dnsprovider` 防护与去冗余**
   - `dnsaccount.OpenAdapter` 与 `Route.Open` 增加 `nil` 防护；`dnsprovider/challenge.go` `CleanUp` 安全校验 `sync.Map` 类型断言；`dnsprovider/cloudflare.go` 移除仅测试使用的 `ListARecords` / `CreateARecord` / `UpdateARecord` 冗余包装，并更新 `client_test.go` 直接使用通用 `ListRecords` / `CreateRecord` / `UpdateRecord`。

5. **测试治理**
   - 新增 `internal/apps/openflare/dnsaccount/logics_test.go`，覆盖区域最长后缀匹配、`preferred` 去歧义、`strictParent`、空值/未就绪防护及 `Refresh`/`RefreshHandler` 失败状态持久化；
   - 在 `internal/openflare/dnsprovider/adapters_test.go` 补充凭证/能力校验与 `429 Retry-After` 重试及错误解包测试；
   - 在 `internal/apps/openflare/cloudflare/routers_test.go` 补充同步接口 `404`/跨组归属、空 DB 全端点 `500` 脱敏及零 panic 验证。

### 验证结果

- `golangci-lint run ./internal/apps/openflare/cloudflare/... ./internal/apps/openflare/dnsaccount/... ./internal/openflare/dnsprovider/... ./internal/repository/...`：0 issues。
- `go test -count=1 -race ./internal/openflare/dnsprovider/... ./internal/apps/openflare/dnsaccount/... ./internal/apps/openflare/cloudflare/... ./internal/apps/openflare/smartdns/... ./internal/apps/openflare/tls/... ./internal/apps/openflare/zone/... ./internal/apps/openflare/agent/... ./internal/repository/... ./internal/repository/logstore/... ./tests/integration/...` 与 `go test -count=1 ./internal/apps/openflare/node/...`：全部通过。
- `make swagger`、`go build -o /dev/null ./cmd/server`、`tools/lint/update_go_license.sh --check` 与 `go run ./tools/codegen/generate-automation-catalog -check` 全部通过。

## M18 SmartDNS 与网络质量探测 (`smartdns-and-network-quality`)

涉及路径：`internal/apps/openflare/smartdns`、`internal/apps/openflare/netintel`、`internal/apps/openflare/netquality`、`internal/apps/openflare/nettools`、`internal/apps/openflare/qualityapi`、`internal/apps/openflare/ping`、`internal/openflare/protocol/smartdns.go`、`internal/repository/openflare_smartdns.go`、`internal/repository/openflare_network_intel.go`、`internal/repository/openflare_ping.go`

### 发现的问题

1. **反向依赖与分层破坏（Architectural Erosion / Leaky Abstraction）**
   - `internal/openflare/protocol/smartdns.go` 直接导入 `internal/apps/openflare/qualityapi`，导致底层线协议包反向依赖上层 `apps`。
   - `smartdns`（`settings.go`、`overview.go` 直接用 `logstore`/`db.DB`；`snapshot.go` 跨领域 N+1+M 查询 Cloudflare 表）、`netintel`（直接读 `db.DB` / 操作 `db.Redis`）、`netquality`（`histogram.go` 存在 `init()`、多个文件直检 `db.DB`）、`nettools`（绕过 `qualityapi` 直接耦合 `netquality` 内部、手写缓存与直调 `db.DB`/`db.Redis`/`gorm`）、`agent`/`node` 直接硬调 `ping.AttachNewNode`/`DetachDeletedNode`。

2. **并发竞争、缓存泄漏与数据丢失隐患（Critical Concurrency & Correctness Bugs）**
   - `netquality/predictor.go`：`Predictor.asProfiles` 在并发 SmartDNS 预测路径（`getASProfile`）下无锁读写触发 `concurrent map read and map write` panic；`p.now` 在加载时冻结，导致 `predictionCache` 的 5 分钟 TTL 永远不因时间推进而失效。
   - `netquality/passive_collector.go`：`FlushNow` 先清空交换内存桶再检查 `db.DB(ctx) == nil`，且落库失败未保护样本；`evictOldestColdBucketLocked` 仅淘汰 `sampleCount <= 1` 的冷桶，满容量后后续新样本被永久丢弃。
   - `netquality/rollup_task.go`：仅拉取近 24h 样本却按 7d 清理，24h–7d 未采样的矩阵行停留在过期置信度而未转为 `stale` 状态。
   - `ping/scheduler.go`：`ReloadSchedule` 释放锁等待 `wg.Wait()` 期间允许并发重载造成旧快照覆盖新调度；`StartScheduler` 非幂等会重复注册 `lifecycle.OnShutdown`；`runIntervalLoop` 缺 panic 恢复与单次派发超时。
   - `nettools/task_store.go`：`HandleNetProbeResult` 与过期清理未同步维护淘汰队列 `order` 导致 map 内存增长，且 `cloneTaskState` 序列化出错直接返回原指针产生并发别名。
   - `nettools/safety.go`：`isBlockedAddr` 未统一使用 `!addr.IsGlobalUnicast()`，漏掉 `255.255.255.255` 与 `240.0.0.0/4`。
   - `smartdns/instances.go` 与 `middleware.go`：仅凭共享发现令牌注册时允许传入已存在 `instance_id` 直接返还既有 `access_token` 明文；`DNSInstanceAuth` 在 DB 错误返回 500 前未记录日志；`RegisterDNSInstance` 吞掉非 NotFound DB 错误；`DeleteInstance` / `DeletePolicy` 并发删除存在 TOCTOU（本应 404 变为 500）。

3. **错误边界失效、静默吞错与 Swagger 漂移（Error Boundary / Logging / Spec）**
   - `nettools/routers.go`（17 个端点）与 `ping/routers.go`（8 个端点）及 `agent/routers.go:241` 广泛使用 `httpx.AbortBadRequestOnError` / `httpx.AbortNotFoundIfMissing`，将数据库/网络/系统故障误判为 `400 Bad Request` 并直接向外泄漏原始错误且完全不记 `logger.ErrorF`；`UpdateProbeTarget` / `DeleteProbeTarget` 将 `404` 变为 `400`。
   - `nettools/routers.go` 使用未导出 `nettools.triggerSyncRequest` 生成 Swagger，`TriggerNetIntelSyncHandler` / `VerifyDelegationHandler` / `QuarantineInstanceHandler` 依赖 `ContentLength > 0` 跳过分块请求体解析；`smartdns/routers.go` `ValidatePolicyHandler` / `AgentWebSocketHandler` 缺失 `@Failure 500`/`400` 注解；`nettools` 与 `ping` 的 Swagger `@Failure` 与实现严重不符。
   - `netintel/sync.go` 存在同步失败仍返回 `nil` 让定时任务虚报成功、`bgptools-asn-tags.txt` 未更新仍记入 `UpdatedFiles`、全失败时覆盖清空本地文件等问题；多处存在 `_ = json.Unmarshal`/`Marshal` 与静默吞掉 repo 错误。

4. **巨石文件臃肿、性能浪费与重复代码（Accidental Complexity & Bloat）**
   - `nettools/logics.go`（1,409 行）、`smartdns/jdm.go`（1,203 行）、`nettools/upstream_graph.go`（1,199 行）、`repository/openflare_network_intel.go`（1,014 行）、`netquality/predictor.go`（987 行）、`netquality/rollup_task.go`（968 行）、`netquality/auto_probe_task.go`（876 行）、`smartdns/embedded_go_dns.go`（760 行）、`smartdns/scoring.go`（751 行）、`smartdns/routers.go`（743 行）、`netintel/sync.go`（717 行）、`ping/logics.go`（660 行）。
   - `smartdns` 存在：无用的 `CompiledSnapshotBundle.GzipBytes` 重复压缩、`Scoring` 每次查询重复反序列化与校验 JDM、Switch 菱形 DAG 缺少节点去重、`contains(...)` 函数语法死分支、`scoring.go` 死赋值、`errs.go` 未使用常量，以及 `assembleDomainRoutes` N+1+M 查询与 ClientProfile 构造重复。
   - `ping/logics.go` `downsamplePingRecords` 同时保留均值与 `-1` 丢包点可超出 `maxPoints` 上限；`cleanNodeIDSlice` / `dedupeStrings` 重复。

5. **测试覆盖与质量缺口**
   - `netquality` 缺少并发 `QualityProvider`、`FlushNow` 空 DB 保护及 `asProfiles` 并发压力测试，并存在无意义空操作测试代码；`ping` 缺少 `routers.go`、调度器并发重载及 `downsamplePingRecords` 测试；`nettools` 缺少 `500` 脱敏、`404` 探针目标、Class E SSRF 拦截及 Swagger 类型校验；`smartdns` 缺少路由鉴权/409/404/500、JDM `contains(...)` 及发现令牌劫持防护测试。

### 修复与治理措施

1. **消除线协议包反向依赖与统一共享契约**
   - 新增 `internal/openflare/protocol/quality_snapshot.go`，将 `CompactQualitySnapshot`、`CompactQualityEntry`、`CompactNodePrior` 与 schema version 下沉至线协议包；`qualityapi/types.go` 改为类型别名，`protocol/smartdns.go` 不再导入 `internal/apps/openflare/qualityapi`，底层协议包反向依赖上层业务包的问题消除。
2. **修复并发竞态与数据正确性缺陷**
   - `netquality/predictor.go` 为 `asProfiles` 增加 `sync.RWMutex` 与双检锁；预测缓存 TTL 改用真实 `time.Now()` 判断，不再被构造时冻结的 `p.now` 永久命中。
   - `netquality/passive_collector.go` 将 DB 可用性检查前置到清空交换桶之前；落库失败的桶通过 `requeueUnsavedBuckets` 合并回内存桶；容量淘汰在无冷桶时淘汰最老桶，避免新样本被永久丢弃；关闭时等待 flush 协程退出。
   - `netquality/rollup_task.go` 对 24h–7d 内未再刷新的矩阵行生成 `stale` 行并将置信度衰减一半，二次 rollup 不再重复衰减；样本加载达到上限时记录告警。
   - `ping/scheduler.go` 增加 `reloadGen` 代际号，防止并发重载时旧快照覆盖新调度；`StartScheduler` 用 `sync.Once` 保证关机钩子只注册一次；`downsamplePingRecords` 严格限制输出点数。
   - `nettools/task_store.go` 统一 `storeTaskLocked` 维护淘汰队列，Redis 水合的任务同样纳入上限；`cloneTaskState` 失败不再返回原指针别名；`safety.go` 使用 `IsGlobalUnicast` 并补充 `240.0.0.0/4` 与广播地址拦截。
   - `smartdns` 修复发现令牌可复用既有 `instance_id` 并领取其 access token 的越权路径（改为 `409`，仅已认证实例可刷新）；删除实例/策略的并发未命中统一映射 `404`；DB 认证失败先记录日志再返回 `500`。
3. **收敛错误边界与分层依赖**
   - `netintel` 同步在单数据集失败时返回聚合错误，tag 成员全量下载失败时保留旧文件并计入错误；任务执行记录错误摘要；配置读取对非 `ErrRecordNotFound` 失败记录日志。
   - `nettools` 引入 `validationError` / `notFoundError`，Handler 统一经 `abortNetToolsError` 映射 `400/404/500`（内部错误脱敏并记录日志）；移除若干 `db.DB(ctx)` 直查守卫，改由仓储返回错误；探针目标的重复查询与节点查询不再吞错；支持空请求体与分块请求体；导出 `TriggerSyncRequest` 供 Swagger 使用并补齐 `500` 注解。
   - 新增 `repository.Available(ctx)` 作为数据库可用性接缝，`netquality` 的后台任务、预测器与采集器不再直接依赖 `internal/infra/persistence`；`agent` 的 Ping 上报区分校验错误（`400`）与内部错误（`500` + 日志）。
   - `smartdns` 设置读取对配置失败记录日志，发现令牌初始化失败不再被静默忽略；补齐策略校验与 Agent WebSocket 的 `500` Swagger 注解。
4. **拆分巨石文件与去除重复开销**
   - `nettools/logics.go`（1,409 行）拆分为 `contracts.go`、`probes.go`、`dns.go`、`intel.go`、`quality.go`、`status.go`、`helpers.go`；`upstream_graph.go`（1,199 行）拆分为 `upstream_graph.go`、`upstream_resolve.go`、`upstream_build.go`。
   - `netquality` 将 `predictor.go`、`rollup_task.go`、`auto_probe_task.go` 的推断、最终聚合与结果摄取逻辑拆至 `predictor_infer.go`、`rollup_finalize.go`、`probe_ingest.go`。
   - `internal/repository/openflare_network_intel.go`（1,014 行）按聚合根拆分为 `openflare_network_quality.go`、`openflare_as_topology.go`、`openflare_traceroute.go`、`openflare_node_intel.go`、`openflare_probe_target.go`。
   - `smartdns/jdm.go`（1,203 行）拆分为 `jdm.go`、`jdm_validate.go`、`jdm_eval.go`、`jdm_condition.go`；`assembleDomainRoutes` 改为分组/成员/域名三次批量查询，新增 `ListCFPointingMembersByGroupIDs` 与容错版 `ListExistingZoneDomainsByIDs`，消除 N+1+M 查询；快照构建移除重复 gzip 压缩；JDM 校验结果按内容缓存复用，避免每次 DNS 查询重复反序列化；删除未使用的错误常量。
5. **测试治理**
   - `netintel`：新增下载失败保留旧 `bgptools-asn-tags.txt` 且返回聚合错误的用例；修正跳过文件统计断言，移除无断言的 bzip2 调用。
   - `netquality`：修正 `PrefixSketch` 饱和测试的无效 IP 构造；新增并发 `QualityProvider` 评估、空 DB `FlushNow` 保留桶、rollup 未刷新行转 stale 且置信度只衰减一次的行为测试。
   - `ping`：新增路由层错误映射与空 DB `500` 脱敏、`downsamplePingRecords` 上限、调度器并发重载与幂等启动测试。
   - `nettools`：补充 `255.255.255.255`、`240.0.0.1` SSRF 拦截、删除/更新缺失资源 `404`、空 DB `500` 脱敏断言。
   - `smartdns`：新增 JDM 校验缓存复用测试，以及发现令牌 `instance_id` 劫持返回 `409`、已认证刷新保留 token、删除竞态 `404`、embedded 实例保护测试。

### 验证结果

- `go test -count=1 -race ./internal/apps/openflare/netquality/...` 通过（46s，覆盖并发预测、采集与 rollup 路径）。
- `go test -count=1 ./internal/apps/openflare/{netintel,ping,smartdns,nettools,agent}/... ./internal/repository/... ./internal/repository/logstore/...` 全部通过。
- `golangci-lint run` 覆盖 M18 相关包：0 issues。
- `make swagger`、`go build ./...` 与 `tools/lint/update_go_license.sh --check` 通过。

## M19 边缘节点、Agent 协议与实时运维 (`node-agent-and-realtime`)

涉及路径：`internal/apps/openflare/node`、`agent`、`apply_log`、`credential`、`exec`、`websocket`、`internal/openflare/protocol`、`internal/listener`

### 发现的问题

1. **节点管理错误边界失效与重复映射（Leaky Abstraction / Error Boundary）**
   - `node/routers.go` 的 `handleLogicError` 仅识别 `gorm.ErrRecordNotFound`，其余任何错误统一走 `httpx.AbortNotFoundIfMissing` 的兜底分支返回 `400` 并直接输出 `err.Error()`；数据库不可用、唯一键冲突、GitHub 释放查询失败等内部异常会被误报为客户端参数错误，且不记录服务端日志。
   - `GetNodeHandler` 单独重复编写 `gorm.ErrRecordNotFound`/内部错误分支，与其他 handler 语义不一致；节点校验、冲突、隔离、离线同步等业务错误均为裸 `errors.New`，无法稳定映射为 `400/404/409`。
   - 大量节点接口缺少 `@Failure 500` Swagger 注解，与实际错误行为不符。

2. **Agent 注册/心跳错误语义与鉴权中间件缺陷（Change Coupling / Fragile Matching）**
   - `agent/routers.go` 使用 `err.Error() == errNodeQuarantined` 精确字符串比较判断隔离状态，文案调整即导致 `403` 退化为 `400`；其余 DB/仓库异常统一经 `httpx.AbortBadRequestOnError` 返回 `400` 并泄漏底层错误。
   - `agent/middleware.go` 的 `Auth`/`RegisterAuth` 将 access token 查询失败（含数据库故障）一律映射为 `401`；`RegisterAuth` 还会吞掉 discovery token 校验的持久化错误，使服务端故障伪装成凭证无效。

3. **配置下发日志与远程执行模块同类错误边界问题**
   - `apply_log/routers.go` 与 `exec/routers.go` 均把任意 logic 错误交给 `AbortBadRequestOnError` 或仅识别 NotFound 的 helper，`ListPage`/`Cleanup`/`ListTasks` 等查询失败会以 `400` 返回并暴露 SQL/存储错误。
   - `exec/logics.go` 的输入校验错误（空命令、超长命令、无有效节点、任务 ID 为空、结果载荷非法）均为裸错误，缺少可判定的类型。

4. **核心域对运维模块的反向硬依赖（Shotgun Surgery）**
   - `node.CreateNode`、`node.DeleteNode` 与 `agent.RegisterWithDiscovery` 直接导入并调用 `ping.AttachNewNode` / `ping.DetachDeletedNode`；节点域与 Agent 注册流程因此与延迟探测域强耦合，任何节点生命周期扩展都需要跨三个包修改。

5. **测试覆盖缺口**
   - 缺少节点/Agent/配置下发日志/远程执行的 HTTP 错误映射与空 DB 脱敏测试；节点删除/Agent 注册与 ping 任务联动的行为没有通过领域事件契约验证。

### 修复与治理措施

1. **重塑节点管理错误类型与 Handler 映射**
   - 在 `node/errs.go` 引入带 HTTP 状态的 `logicError` 以及 `newValidationError` / `newConflictError`；`normalizeNodeInput`、`CreateNode`、`UpdateNode`、Edge 更新、隔离与强同步等路径改用类型化错误。
   - `node/routers.go` 的 `handleLogicError` 统一映射 `400/404/409`，未知错误记录 `logger.ErrorF` 后返回安全的 `errNodeOperationFailed`；`GetNodeHandler` 复用统一 helper，删除重复分支。
   - 为全部节点接口补齐 `@Failure 500` 注解并重新生成 Swagger。

2. **统一 Agent 错误语义与鉴权失败分类**
   - 在 `agent/errs.go` 引入 `agentError` 与校验/冲突构造器；注册、心跳、应用日志、TLS 等路径的隔离（`403`）、节点缺失（`404`）、引擎/凭证冲突（`409`）、输入非法（`400`）全部类型化。
   - `agent/routers.go` 新增 `abortAgentError` / `abortAgentErrorWithContext`，按状态映射响应并在隔离场景自动写 `X-OpenFlare-Quarantined`，移除字符串比较；`ReportApplyLogHandler` 等不再向客户端泄漏仓库错误。
   - `agent/middleware.go` 区分 `gorm.ErrRecordNotFound`（`401`）与数据库/系统故障（记录日志后 `500`）；`RegisterAuth` 不再吞掉 discovery token 校验的持久化错误；`agent.ValidateDiscoveryToken` 将节点域的校验错误转换为 Agent 错误语义。
   - 为全部 Agent 接口补齐 `@Failure 500` 注解。

3. **修复配置下发日志与远程执行的错误边界**
   - `apply_log/errs.go` 新增 `validationError` 与 `errApplyLogOperation`，`Cleanup` 保留天数越界改为类型化 `400`；`routers.go` 新增 `abortApplyLogError`，仓储失败记录日志并返回脱敏 `500`，补齐 `@Failure 500`。
   - `exec/errs.go` 新增 `validationError`，命令/节点/任务 ID/结果载荷校验全部类型化；`exec/routers.go` 的 `handleLogicError` 映射 `400`、`404`（含 `gorm.ErrRecordNotFound`）与脱敏 `500`，补齐 `@Failure 500`。

4. **以领域事件解除节点/Agent 对 ping 的硬依赖**
   - 新增 `internal/listener/node_lifecycle.go`，定义 `NodeRegistered` / `NodeDeleted` 事件与 `OnNodeRegistered` / `OnNodeDeleted` / `Emit*`。
   - `node.CreateNode`、`node.DeleteNode` 与 `agent.RegisterWithDiscovery` 改为发出领域事件，移除对 `apps/openflare/ping` 的直接导入；`bootstrap.RegisterSecurityDomainEvents` 订阅事件并调用 `ping.AttachNewNode` / `ping.DetachDeletedNode`，跨模块副作用回到装配层。

5. **测试治理**
   - 新增 `node/routers_test.go`：覆盖空名称 `400`、缺失节点 `404`、禁用数据库时列表/详情/创建均返回脱敏 `500` 且不包含 `database`。
   - 新增 `agent/routers_test.go`：覆盖应用日志版本缺失/结果非法的 `400`、正常 `200` 与禁用数据库后的脱敏 `500`。
   - 新增 `apply_log/routers_test.go`：覆盖保留天数越界 `400` 与空 DB 列表 `500` 脱敏。
   - 新增 `listener/dispatcher_test.go` 节点生命周期事件用例，验证空 NodeID 不派发、注册/删除事件按序送达。

### 验证结果

- `go test -count=1 -race ./internal/apps/openflare/node/... ./internal/apps/openflare/agent/... ./internal/apps/openflare/apply_log/... ./internal/apps/openflare/exec/... ./internal/apps/openflare/websocket/... ./internal/apps/openflare/credential/... ./internal/listener/... ./internal/platform/bootstrap/... ./internal/openflare/protocol/...` 全部通过。
- `golangci-lint run` 覆盖 M19 相关包：0 issues。
- `make swagger`、`go build ./...` 与 `tools/lint/update_go_license.sh --check` 通过。

## M20 内网穿透隧道与中继管理 (`tunnel-control`)

涉及路径：`internal/apps/openflare/tunnel`

### 发现的问题

1. **错误边界依赖字符串匹配且内部异常伪装为 `400`（Fragile Mapping / Leaky Abstraction）**
   - `tunnel/routers.go` 的 `handleTunnelLogicError` 用 `switch err.Error()` 精确匹配冲突/隔离文案决定 `409/403`，任何文案调整都会让业务错误退化为 `400`；未识别的数据库、GitHub Release 查询、存储失败统一通过 `AbortBadRequest(c, err.Error())` 返回，既泄漏底层细节又不记录日志。
   - 隧道池、隧道、Relay、Connector 的校验/冲突/隔离/缺失错误全部是裸 `errors.New`，Handler 无法稳定映射状态码。

2. **应用层直接编写数据库事务（Architectural Erosion）**
   - `tunnel/pool_logics.go` 的 `CreatePool` 与 `UpdatePool` 直接调用 `db.DB(ctx).Transaction`，在业务层重复实现 “默认池互斥 + 池字段写入” 事务，绕过 `repository`；同时以 `errors.New("database not initialized")` 自行判断数据库可用性。

3. **Relay/Tunnel 鉴权中间件吞掉持久化错误（Error Boundary / Security）**
   - `AuthenticateRelayToken`、`AuthenticateTunnelToken` 与 `ValidateRelayDiscoveryToken` 将数据库查询失败一律转换为“令牌无效”，导致 `tunnel/middleware.go` 在数据库故障时返回 `401` 而非 `500`，可能诱发客户端反复重试或误判凭证失效。
   - `TunnelAuth` 对 `CheckConnectorNotRevoked` 的错误直接忽略（`revErr == nil && revoked`），数据库不可用时吊销状态检查被静默跳过，存在放行已吊销连接器的风险。

4. **巨石文件与变更冲突（Shotgun Surgery）**
   - `routers.go`（1,025 行）混杂中继池、Relay、Tunnel、Agent 协议四类路由；`tunnel_logics.go`（1,046 行）与 `relay_logics.go`（796 行）混合 CRUD、部署视图、拓扑与规范化逻辑。

5. **测试与 Swagger 缺口**
   - 缺少隧道池 Handler 错误映射、数据库不可用脱敏、Agent 鉴权错误分类测试；隧道相关接口普遍缺少 `@Failure 500`。

### 修复与治理措施

1. **类型化隧道错误与 Handler 映射**
   - 在 `tunnel/errs.go` 增加 `logicError`（`400/404/409`）、`quarantineError` 与构造函数；将 79 处裸错误按校验、缺失、冲突、隔离分类替换。
   - `handleTunnelLogicError` 改为 `errors.As` 映射：隔离错误写 `X-OpenFlare-Quarantined` 并返回 `403`，业务错误映射 `400/404/409`，未知错误记录 `logger.ErrorF` 后返回脱敏 `errTunnelOperationFailed`。
2. **事务下沉至仓储层**
   - `CreatePool`/`UpdatePool` 复用 `repository.CreateTunnelRelayPool` 与 `repository.UpdateTunnelRelayPoolFields`（二者已内聚默认池互斥事务），删除业务层 `db.DB`/`gorm.DB` 事务与“database not initialized”判断。
3. **修复鉴权中间件的错误分类与吊销检查**
   - `AuthenticateRelayToken`/`AuthenticateTunnelToken` 仅在 `gorm.ErrRecordNotFound` 时返回“令牌无效”，其余仓储错误向上传播；`ValidateRelayDiscoveryToken` 同样区分缺失配置与持久化失败。
   - `middleware.go` 新增 `isTunnelValidationError` 与 `abortTunnelAuthFailure`：校验错误返回 `401`，系统错误记录日志后返回脱敏 `500`；`TunnelAuth` 对吊销检查失败立即返回 `500`，不再静默放行。
4. **按领域拆分路由与逻辑文件**
   - `routers.go` 拆为 `routers.go`（公共 helper）、`routers_pool.go`、`routers_relay.go`、`routers_tunnel.go`、`routers_agent.go`。
   - `tunnel_logics.go` 拆出 `tunnel_service.go`（端口服务 CRUD/规范化）与 `tunnel_view.go`（拓扑与视图组装）；`relay_logics.go` 拆出 `relay_view.go`（部署视图、地理位置与状态计算）。
   - 为全部隧道接口补齐 `@Failure 500` 并重新生成 Swagger。
5. **测试治理**
   - 新增 `tunnel/routers_test.go`：覆盖非法 `pool_key` 的 `400`、重复池的 `409`、缺失池的 `404`、禁用数据库时列表脱敏 `500`，以及 Relay 鉴权在“无效令牌”与“数据库故障”下分别返回 `401`/`500`。

### 验证结果

- `go test -count=1 ./internal/apps/openflare/tunnel/...` 通过。
- `golangci-lint run ./internal/apps/openflare/tunnel/...`：0 issues。
- `make swagger`、`go build ./...` 与 `tools/lint/update_go_license.sh --check` 通过。

## M21 Pages 静态托管与发布归档 (`pages-hosting`)

涉及路径：`internal/apps/openflare/pages`、`internal/openflare/pagesarchive`

### 发现的问题

1. **Pages 错误边界不一致且存在字符串分派（Fragile Mapping / Leaky Abstraction）**
   - `pages/routers.go` 的 `handleLogicError` 仅识别 `gorm.ErrRecordNotFound`，其余仓储/存储/压缩包错误统一由 `httpx.AbortNotFoundIfMissing` 兜底返回 `400` 并输出原始 `err.Error()`。
   - `handleSourceLogicError` 通过 `switch err.Error()` 精确匹配 20 余个部署源错误文案决定 `400/409`，文案调整即导致状态码漂移；其余来源错误与数据库失败混在 `default` 分支。
   - `logics.go`、`source*.go`、`github_source*.go` 中的项目/部署/包/来源校验错误均为裸 `errors.New`，无法被 Handler 稳定分类。

2. **Pages 仓储层空数据库防护缺失（Reliability）**
   - `repository/openflare_pages.go` 的 `ListPagesProjects`、`GetPagesProjectByID`、`ListPagesDeployments`、`ListPagesDeploymentFiles`、`CountPagesDeploymentsByProjectID` 等直接链式调用 `db.DB(ctx)`；数据库未初始化时触发空指针 panic，而不是返回可映射的 `500`。
   - `openflare_pages_source.go` 的来源读取、租约抢占、到期恢复与候选查询，以及 `WithPagesTx` 同样缺少空 DB 防护；`openflare_pages_cleanup.go` 在获取方言名时直接解引用数据库。

3. **巨石业务文件（Shotgun Surgery）**
   - `pages/logics.go` 达 1,380 行，混合项目 CRUD、部署上传/清理、激活动作、快照一致性、压缩包读取与历史 Upload 迁移等六个子域，任何部署或激活流程调整都集中在同一文件产生冲突。

4. **测试缺口**
   - 缺少 Pages Handler 的 `400/404/500` 映射与空数据库脱敏测试；仓储层空 DB panic 没有回归用例。

### 修复与治理措施

1. **类型化 Pages 错误并统一 Handler 映射**
   - 在 `pages/errs.go` 增加 `logicError`（`400/404/409/500`）与校验/缺失/冲突/内部构造器；将项目、部署、压缩包、部署源与 GitHub 来源路径的裸错误按语义替换。
   - `handleLogicError` 与 `handleSourceLogicError` 统一委托 `abortPagesError`：类型化错误映射对应状态；`gorm.ErrRecordNotFound` 映射 `404`；未知错误记录 `logger.ErrorF` 后返回脱敏 `errPagesOperationFailed` / `errPagesSourceInternal`，彻底移除来源错误的字符串 `switch`。
2. **补齐 Pages 仓储空数据库防护**
   - 在 `repository/openflare_pages.go` 增加 `pagesDB(ctx)` 统一守卫，重写项目/部署/文件/计数查询；`HasPagesProjectsTable` 在无 DB 时返回 `false`。
   - `WithPagesTx`、来源读取/租约/到期恢复/候选查询与孤儿上传清理全部改用 `pagesDB`，数据库不可用时返回 `errDatabaseNotInitialized` 而非 panic。
3. **按子域拆分 Pages 业务文件**
   - `pages/logics.go` 拆分为 `logics.go`（共享常量/类型）、`pages_projects.go`（项目 CRUD 与视图）、`pages_deployments.go`（上传、清理、删除）、`pages_activation.go`（激活事务、快照与入口校验）、`pages_package.go`（包哈希、打开与历史 Upload 迁移）。
4. **测试治理**
   - 新增 `pages/routers_test.go`：覆盖空名称 `400`、缺失项目 `404`、禁用数据库时列表返回脱敏 `500` 且不包含 `database`，并作为仓储空 DB 防护的回归用例。

### 验证结果

- `go test -count=1 ./internal/apps/openflare/pages/... ./internal/repository/...` 通过（并行运行时既有 Redis Pub/Sub 用例偶发竞争，串行复跑通过，与本次修改无关）。
- `golangci-lint run ./internal/apps/openflare/pages/... ./internal/openflare/pagesarchive/... ./internal/repository/...`：0 issues。
- `go build ./...` 与 `tools/lint/update_go_license.sh --check` 通过。

## M22 可观测性、看板统计、UptimeKuma 与 GeoIP (`observability-dashboard-kuma`)

涉及路径：`internal/apps/openflare/observability`、`dashboard`、`uptimekuma`、`geoip`、`internal/apps/geoip`

### 发现的问题

1. **可观测性与看板 Handler 错误边界失效（Error Boundary / Leaky Abstraction）**
   - `observability/routers.go` 的全部 10 个查询与清理端点均使用 `httpx.AbortBadRequestOnError`，把存储/日志库故障、SQL 错误与内部异常统一返回 `400` 并输出原始 `err.Error()`；参数校验错误（状态码、时间窗口、分桶分钟）也是裸 `errors.New` 字符串，无法与内部错误区分。
   - `dashboard/routers.go` 的 `GetOverviewHandler` 同样将任意聚合失败映射为 `400`，且未记录服务端日志。

2. **巨石文件（Shotgun Surgery）**
   - `observability/access_log_logics.go` 达 1,184 行，混合概览、分页列表、折叠日志、IP 汇总、IP 趋势、IP 分析与清理等子域，IP 维度调整与日志列表调整频繁冲突。

3. **测试缺口**
   - 缺少 Handler 层“参数错误 `400` / 内部错误 `500` 脱敏”的测试；已有用例集中在校验函数与聚合纯函数。

### 修复与治理措施

1. **类型化观测错误与统一映射**
   - 在 `observability/errs.go` 增加 `validationError`、`errObservabilityOperation` 与 `newValidationError`；将 `access_log_logics.go` 中的状态码、时间窗口、分桶分钟等校验错误改为类型化。
   - `observability/routers.go` 新增 `abortObservabilityError`：校验错误返回 `400`，其余错误记录 `logger.ErrorF` 后返回脱敏 `500`；全部端点替换 `AbortBadRequestOnError`。
   - `dashboard/routers.go` 改为记录日志并返回脱敏 `errDashboardLoadFailed`，不再将聚合失败伪装为参数错误。
2. **拆分 IP 分析子域**
   - 将 `access_log_logics.go` 中的 IP 汇总、IP 趋势、IP 分析与相关规范化函数拆至 `access_log_ip.go`，列表/概览/折叠/清理保留在原文件。
3. **测试治理**
   - 新增 `observability/routers_test.go`：覆盖非法状态码 `400`，验证参数校验错误不再被通用内部错误吞并。

### 验证结果

- `go test -count=1 ./internal/apps/openflare/observability/... ./internal/apps/openflare/dashboard/... ./internal/openflare/uptimekuma/... ./internal/apps/geoip/...` 通过。
- `golangci-lint run ./internal/apps/openflare/observability/... ./internal/apps/openflare/dashboard/... ./internal/openflare/uptimekuma/... ./internal/apps/geoip/...`：0 issues。
- `go build ./...` 与 `tools/lint/update_go_license.sh --check` 通过。

## M23 集成测试基建与跨模块契约校验 (`integration-test-suite`)

涉及路径：`internal/testhelper`、`tests/integration`

### 发现的问题

1. **内存 SQLite 连接隔离导致异步测试假失败（Test Infrastructure Flaw）**
   - `tls` 测试的 `setupTLSTestDB` 直接 `gorm.Open(sqlite.Open(":memory:"))` 且未限制连接数。内存 SQLite 的数据库按连接隔离，异步 ACME goroutine 获取新连接后看不到测试 goroutine 迁移的表，日志持续出现 `no such table: of_tls_certificates`，`TestTLSCertificateHandlersErrorClassificationAndAsyncConvert` 的 `require.Eventually` 稳定性依赖调度时序。
2. **Pub/Sub 监听订阅确认缺失导致配置热更新竞态（Race）**
   - `cap/runtime_settings.go` 的 `startInvalidationListener` 在后台 goroutine 内才调用 `Subscribe`；`CurrentSettings` 返回时订阅可能尚未建立，测试（以及启动早期真实请求）在订阅确认前发布失效消息会丢失，`TestRuntimeSettings_LazyRedisAndPubSubInvalidation` 会读到旧值。
3. **测试项审计结论**
   - 复查 `tests/integration` 与 `internal/testhelper`：未发现断言“配置项个数”、硬编码界面文案或仅打印日志的无效用例；现有断言集中在 HTTP 状态、统一响应信封、持久化结果与跨模块行为契约，予以保留。

### 修复与治理措施

1. **固定内存 SQLite 连接**
   - 在 `tls/logics_test.go` 的 `setupTLSTestDB` 中获取 `*sql.DB` 并 `SetMaxOpenConns(1)`，确保异步 goroutine 与测试共享同一内存数据库；日志中的 `no such table` 与 `Eventually` 超时消失。
2. **同步 Pub/Sub 订阅确认**
   - `cap/runtime_settings.go` 改为先在调用协程内 `Subscribe` 并 `Receive` 确认订阅（2 秒超时），成功后再启动消费 goroutine；订阅失败记录日志并释放连接，避免“监听已启动但实际未订阅”的静默窗口。
3. **集成测试基建复核**
   - 保留 `internal/testhelper.SetupTestEnvironment` 的统一 DB/Redis/配置 seed 与清理钩子；本次不删除任何集成用例，避免削弱跨模块契约覆盖。

### 验证结果

- `go test -count=1 -p 1 ./...`：97 个包全部通过（含 `tests/integration`），此前 `cap` 与 `tls` 的两个不稳定用例连续复跑通过。
- `golangci-lint run ./internal/apps/cap/... ./internal/apps/openflare/tls/...`：0 issues。
- `go build ./...` 与 `tools/lint/update_go_license.sh --check` 通过。
