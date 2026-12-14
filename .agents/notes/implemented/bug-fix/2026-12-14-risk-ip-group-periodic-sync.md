# Agent Note: 内置高风险 IP 组改为定时拉取 IP 画像

Status: implemented

## Problem

内置高风险 IP 组（`builtin_key = "high_risk"`）长期停留在「待评分」且成员为空。原设计在 [IP 情报沿用已有分组](../feature/2026-12-12-ip-intelligence-groups.md) 中把高风险组排除出 `ListDueWAFIPGroups` 与手动同步入口，等待评分管道调用 `waf.ApplyIPRiskSnapshot` 推送整批快照；但 `security.AnalyzeNextPage` 并不向 WAF 分组写回，导致 `ApplyIPRiskSnapshot` 无生产调用方，且旧版 1440 分钟默认同步周期与隐藏按钮使用户无法触发或调整同步。

## Decision

彻底解耦评分管道与 WAF 分组：`AnalyzeNextPage` 和时序行为检测继续只负责将版本化评估写入 `of_ip_assessments`，不再感知任何 IP 组；高风险组回归标准 WAF IP 组同步任务（`SyncDueWAFIPGroups`）和手动同步接口（`SyncIPGroup`）。

每次同步从 `of_ip_assessments` 按每个规范化地址取 30 天回看窗口内的最新有效记录，过滤出置信样本非空且评分严格高于 `score_threshold` 的公网地址，计算评分与覆盖率后全量替换 `ip_list` 与 `ext_ips`（先删后插）；成员列表实际变化时才通知边缘节点刷新。同步失败或无效配置仅更新同步状态与失败消息，保留原有成员。

数据库通过独立迁移将未曾同步且仍为 1440 分钟默认值的 `high_risk` 组同步间隔调整为 5 分钟；策略（启停或阈值）变更继续清空旧成员与同步时间并重置待同步，而仅修改同步间隔则保留现有成员并立即重排下次同步。前端移除 `high_risk` 的「待评分」特判和同步按钮屏蔽，统一展示「待同步」、同步间隔输入框与「立即同步」操作；移除无调用方的 `waf.ApplyIPRiskSnapshot` 与 `IPAssessment.Above`。

## Alternatives considered

在 `AnalyzeNextPage` 完成一轮存量扫描后直接收集全表高风险快照并调用 `ApplyIPRiskSnapshot`，可以保留原有推送接口，但会把周期性分页分析与策略分组状态紧耦合，增加控制面任务之间的隐式副作用，也难以单独调整拉取频率或支持按需手动同步。

沿用增量合并并依赖组内 TTL 过期退出旧成员，虽能减少全量写入，但在评分下降或阈值调高后旧地址无法及时退出，也不如按最新画像全量替换清晰可控。

## Consequences

内置高风险组的成员严格与当前最新 IP 画像评分及阈值保持一致，管理员可像官方订阅一样调节同步间隔并随时手动同步，评分管道也保持单一职责与零耦合。代价是每次同步需要按地址分组检索一次 `of_ip_assessments` 最新记录，且未归属站点或窗口截断但已完成评估的高分 IP 也会按阈值入组。

回归测试通过 `TestRiskIPGroup`（SQLite 与 PostgreSQL 双库迁移环境验证定时与手动同步、全量替换、边界与私网过滤、策略/间隔变更及禁用清理）、`TestOfficialSubscriptions` 与 `frontend/tests/openflare/ip-groups.test.tsx` 验证。
