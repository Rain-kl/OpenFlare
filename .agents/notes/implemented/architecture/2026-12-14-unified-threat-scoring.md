# Agent Note: 统一语义威胁评分与分析任务调度解耦

Status: implemented

## Problem

1. 旧版 `behavior-episodes/v5` 将部分场景绑定到硬编码 URL 前缀族（`probeFamily`）并对路径做小写归一化，导致 `/ClientWebServic/...` 等未覆盖入口落入正常分母稀释、大小写混杂碰撞；同时正常 2xx 请求被直接放进 `scan_score` 分母中稀释扫描分数，长路径（`>= 100` rune）在 `RequestSignals` 被丢弃，且官方 CrowdSec HTTP 探测结果仅作展示未参与评分，导致高频多路径扫描与真实风险严重错配。
2. 后台 `AnalyzeNextPage` 批量评分循环原先直接寄生在 `api` 进程的 `temporal_worker` 中，难以在多副本间实现单活互斥与独立启停；界面也缺乏对批处理本身的断点暂停、恢复控制，且基于逻辑看窗起点 `started_us` 估算速率会受暂停时间与 30 天回看锚点影响失真。

## Decision

1. **统一 CrowdSec 声明式场景与 `threat-posture/v1` 评分模型**：
   - 删除 `scan.go` 与历史 `path-scan` 规则、清理 `of_ip_assessments` 与前后端契约中 8 个过时检测器字段，并将时间窗内常规路径截取上限放宽至 256 字节且同时允许 `site_route_id >= 0`（已匹配路由与未匹配站点 421 探测统一进入 CrowdSec 检测器）。
   - 双 CrowdSec 引擎分别承载规则/限流突发（`openflare/repeated-attack-rule`、`openflare/repeated-429`）和全路径探测/异常（`crowdsecurity/http-probing`、`openflare/unrouted-probing`、`openflare/client-error-burst`）；`scoring.go` 基于 `signals` 与独立窗口隔离消除攻防重叠误计，按 `attack_block`（T1190）、`recon_probing`（T1595）、`client_abuse`（T1110）、`rate_abuse`（T1499）四类 MITRE 战术计算时间衰变强度、亚加性融合与协同加分，保证正常流量永不稀释风险分并单列 `mixed_traffic` 标志。
2. **后台评分迁移至 Asynq Worker 与两级控制**：
   - 将 `behavior.Run` 实时检测留在 `api` 进程的 `temporal_worker`（对外收敛为 `DetectorRunning()`）；将存量/增量/重跑评分迁移到系统异步任务 `of_intelligence_analysis`（每分钟由 `w_schedules` 唤醒、关闭成功日志刷屏，10 分钟切片并续派）。
   - 在 `of_intelligence_progress` 新增 `paused`、`elapsed_us`、`lease_token`、`lease_until_us`、`last_error` 列；提交页内仅统计实际运行微秒累加至 `elapsed_us`，保持 `started_us` 作为不可变 30 天锚点，使 `GET /intelligence` 按累计总平均计算 `rate` 和 `eta_seconds`；提供 `POST /intelligence/{start,pause,replay}` 与 `revision` / 租约围栏控制。

## Alternatives considered

- **继续在 `scan.go` 增补敏感路径关键字**：只能被动穷举特征、维护成本高且仍存在正常流量分母稀释及双轨逻辑复杂度，不符合统一时序语义原则。
- **在 `api` 进程内以分布式锁跑长循环替代 Asynq 任务**：无法与平台既有 `worker` / `scheduler` 运维、执行日志（`w_task_executions`）及滚动重启优雅切片能力对齐，且会拉长 API 节点生命周期耦合。
- **在前后端保留 8 个旧评分字段作空值兼容**：会长期污染类型系统、API 契约与 UI 结构，而重构已获批按干净结构清理并用数据库迁移 `202612140003` 重算近 30 天快照。

## Consequences

- 数据库升级至 `202612140002`–`202612140005` 后会自动重置批处理检查点并以 `threat-posture/v1` 全量重算近 30 天 IP 画像；历史快照行可继续读取，直到新版本写回。
- 生产部署中，若未启动任何监听 `default` 队列的 Asynq `worker` 进程，实时检测仍在 `api` 运行，而 `intelligence_settings` 左侧批处理卡片会准确显示评分工作线程离线并禁用启动/重跑操作。
- 现有文档 [observability-design](../../../../docs/design/observability-design.md) 与历史笔记 [behavior-pipeline](./2026-12-13-behavior-pipeline.md) 已更新引用，后续围绕 IP 风险评分或批处理任务的演进均以此结构为基准。

## Verification

- `go test -race -count=1` 覆盖 `migrator`（PostgreSQL + SQLite 双方言与调度默认检查）、`controlplane` 架构约束、`security` 与 `scoring_test.go`（539 次 Citrix 未归属探测、超 100 rune 长路径、正单调性与混合流量、四类场景与重叠互斥、时间衰变、租约/暂停/围栏双库回归）、`tasks/intelligence_analysis_test.go`（显式任务注册、切片与上下文取消安全退出）、`observability`、`logwriter`、`waf`、`agent`、`logstore`、`infra/task`。
- 前端 `vitest` 覆盖 `ip-profiles.test.tsx` 与 `intelligence-settings.test.tsx`（22 项用例）及 `check:i18n` 三语一致性检查（7395 条目）。
