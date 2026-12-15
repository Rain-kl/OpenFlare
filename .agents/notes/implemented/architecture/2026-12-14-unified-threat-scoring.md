# Agent Note: 统一语义威胁评分与分析任务调度解耦

Status: implemented

## Problem

1. 旧版 `behavior-episodes/v5` 将部分场景绑定到硬编码 URL 前缀族（`probeFamily`）并对路径做小写归一化，导致 `/ClientWebServic/...` 等未覆盖入口落入正常分母稀释、大小写混杂碰撞；同时正常 2xx 请求被直接放进 `scan_score` 分母中稀释扫描分数，长路径（`>= 100` rune）在 `RequestSignals` 被丢弃，且官方 CrowdSec HTTP 探测结果仅作展示未参与评分，导致高频多路径扫描与真实风险严重错配。
2. 后台 `AnalyzeNextPage` 批量评分循环原先直接寄生在 `api` 进程的 `temporal_worker` 中，难以在多副本间实现单活互斥与独立启停；界面也缺乏对批处理本身的断点暂停、恢复控制，且基于逻辑看窗起点 `started_us` 估算速率会受暂停时间与 30 天回看锚点影响失真。
3. v1 先按状态码触发场景，再从计数中剔除攻击请求。拦截响应仍能触发第二个场景，IP 组拒绝产生的 403 还可能让同一地址持续入组。统一排除五分钟内的客户端错误又会漏掉独立的认证异常。分项先衰减再封顶，导致高峰过后分数长时间停留在上限。
4. v2 的测试交替访问不同路径，实际样本却连续访问同一路径数十次才换目标。只按新路径累计的漏桶可能在两批之间排空。没有新请求的 IP 还会沿用上次写入时的分数，直到下一轮巡检。

## Decision

1. **统一 CrowdSec 声明式场景与 `threat-posture/v3` 评分模型**：
   - 删除 `scan.go` 与历史 `path-scan` 规则、清理 `of_ip_assessments` 与前后端契约中 8 个过时检测器字段，并将时间窗内常规路径截取上限放宽至 256 字节且同时允许 `site_route_id >= 0`（已匹配路由与未匹配站点 421 探测统一进入 CrowdSec 检测器）。
   - 实时检测和评分共用 `behavior.CandidateScenario`。已拦截请求只接受可核验的攻击主判定。其他请求分别进入多路径探测、未匹配站点探测、同路径 401 或已发布站点 429 场景。路径去掉查询参数和片段，认证失败按路径摘要分桶，线索中不保存原始路径。
   - 回放按请求 ID 去重和排序。每条线索最后一个请求 ID 确定触发请求，评分据此找到对应站点、主机、场景和认证路径，仅聚合该范围的请求。五分钟内的独立行为可分别计分。正常 2xx 请求只用于 `mixed_traffic` 提示。
   - v3 复用回放中已按事件时间排序的未匹配站点 421 请求，按来源、主机维护五分钟路径计数。32 次以上请求中至少三条路径各重复出现，才补充探测证据。起点可早于已经命中的快速探测，合并重叠区间后统一计算强度。补充证据只用于画像评分，实时观察保持原状。
   - 以最近一次同类行为为时间基准，同步衰减峰值、复发加分和分项上限。相同证据再过一个半衰期，分项分数减半。分项融合权重和入组阈值保持原值。`signals_json` 额外保存分项最后命中时的未取整强度。读写共用 `scoreAt`，查询时先逐项衰减再排序并计算协同加分。固定证据的总分只会持平或降低，因此入组查询可继续用写入分数预筛选，再按读取分数判断。旧快照缺失强度时保留原分。
2. **后台评分迁移至 Asynq Worker 与两级控制**：
   - 将 `behavior.Run` 实时检测留在 `api` 进程的 `temporal_worker`（对外收敛为 `DetectorRunning()`）；将存量/增量/重跑评分迁移到系统异步任务 `of_intelligence_analysis`（每分钟由 `w_schedules` 唤醒、关闭成功日志刷屏，10 分钟切片并续派）。
   - 在 `of_intelligence_progress` 新增 `paused`、`elapsed_us`、`lease_token`、`lease_until_us`、`last_error` 列；提交页内仅统计实际运行微秒累加至 `elapsed_us`，保持 `started_us` 作为不可变 30 天锚点，使 `GET /intelligence` 按累计总平均计算 `rate` 和 `eta_seconds`；提供 `POST /intelligence/{start,pause,replay}` 与 `revision` / 租约围栏控制。

## Alternatives considered

- 提高全量巡检频率可以缩短旧分数的可见时间，也会反复扫描未变化的请求。按读时折算只需处理最多四个分项。放大单 IP 读取上限也能覆盖更久的历史，但同批日志取消上限后，所有可评来源的分数和分项都没有变化。保留 8192 条上限及截断标记。

- 只调低 4xx 分值改动最少，但错误的请求依然会触发场景。按时间整段排除能避免重复计分，却会漏掉同一出口下其他客户端的独立行为。按触发请求归类可以保留两组证据。

- **继续在 `scan.go` 增补敏感路径关键字**：只能被动穷举特征、维护成本高且仍存在正常流量分母稀释及双轨逻辑复杂度，不符合统一时序语义原则。
- **在 `api` 进程内以分布式锁跑长循环替代 Asynq 任务**：无法与平台既有 `worker` / `scheduler` 运维、执行日志（`w_task_executions`）及滚动重启优雅切片能力对齐，且会拉长 API 节点生命周期耦合。
- **在前后端保留 8 个旧评分字段作空值兼容**：会长期污染类型系统、API 契约与 UI 结构，而重构已获批按干净结构清理并用数据库迁移 `202612140003` 重算近 30 天快照。

## Consequences

- 数据库升级至 `202612140002`–`202612140005` 时首次重置 v1 检查点。v3 沿用日常巡检和手动“重新检测”，保留旧快照。高风险组在同步时按最新评分筛选，重算完成前各地址可能分属不同模型版本。
- v2 放弃单凭同路径 400、403、404、421 重试推断认证异常。只返回 403 的认证失败因此可能漏报，过期凭据持续请求同一接口也可能触发 401 场景。按路径分桶增加了高基数请求占用的桶数，仍受现有容量限制。
- 生产部署中，若未启动任何监听 `default` 队列的 Asynq `worker` 进程，实时检测仍在 `api` 运行，而 `intelligence_settings` 左侧批处理卡片会准确显示评分工作线程离线并禁用启动/重跑操作。
- 现有文档 [observability-design](../../../../docs/design/observability-design.md) 与历史笔记 [behavior-pipeline](./2026-12-13-behavior-pipeline.md) 已更新引用，后续围绕 IP 风险评分或批处理任务的演进均以此结构为基准。

## Verification

- v3 按每个路径连续 49 次的顺序回放 539 条请求，同时验证两条路径重试、偶发的其他路径、快速和持续探测重叠。对照跨半衰期的读取和原始请求重放，核对分项、加分、历史查询和高风险组筛选。样本参与规则选择，不能据此推断独立流量上的准确率。

- v2 的 `TestThreatPostureAttribution` 覆盖策略拒绝、混合状态码、单路径重试和并发独立行为。`TestThreatPostureSaturatedScoreDecays` 核对封顶后的半衰期。`TestReconcileRefreshThreatPosture` 在 SQLite 和 PostgreSQL 对照重算前后的历史评分与高风险候选名单。合成日志用于验证归类和排序，生产误报率仍需独立标注样本。

- `go test -race -count=1` 覆盖 `migrator`（PostgreSQL + SQLite 双方言与调度默认检查）、`controlplane` 架构约束、`security` 与 `scoring_test.go`（539 次 Citrix 未归属探测、超 100 rune 长路径、正单调性与混合流量、四类场景与重叠互斥、时间衰变、租约/暂停/围栏双库回归）、`tasks/intelligence_analysis_test.go`（显式任务注册、切片与上下文取消安全退出）、`observability`、`logwriter`、`waf`、`agent`、`logstore`、`infra/task`。
- 前端 `vitest` 覆盖 `ip-profiles.test.tsx` 与 `intelligence-settings.test.tsx`（22 项用例）及 `check:i18n` 三语一致性检查（7395 条目）。
