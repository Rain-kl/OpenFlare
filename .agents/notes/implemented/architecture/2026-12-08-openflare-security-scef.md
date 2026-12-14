# Agent Note: openflare-security 与 SCEF v2.1 证据评分

Status: implemented

## Problem

WAF 检测逻辑与边缘编排耦合在 `components/edge/src/policy/` 里：单请求安全特征提取、正文解压、前缀闭合、CSRF 上下文、脱敏预览、IP/UA/路径原语全部散落在代理代码中，无法脱离 Pingora 单测，也无法替换检测引擎。

评分本身也不成立。最初"任一非 observe 规则命中即拦截"的做法让单条 `WARNING` 级弱特征直接阻断请求，多条关联低分信号无法协同；换成 CRS 异常评分（`CRITICAL=5`/`ERROR=4`/`WARNING=3`/`NOTICE=2`，阈值 5）后又出现 `942432` 这类规则在多参数请求中自累加越线。更根本的问题是：残缺请求（正文被 64 KiB 截断、解压截断、二进制跳过、证据被截断）与完整请求拿同一个分值，管理员无法判断"这个 5 分是不是只看到了半个请求"。

## Decision

### 分层：`openflare-security` 独立公共库

`components/shared/security/` 职责严格聚焦单请求安全特征提取、归一化、引擎适配与证据评分，**不含** Pingora 代理、DAG 图编排、PoW 接管与站点路由状态。`openflare-edge` 的 `policy/waf.rs` 保留 DAG 节点编排与 `RequestWhitelist` 调度；检测、有界正文解压与前缀闭合（`normalize/body.rs`）、CSRF 上下文（`normalize/csrf.rs`，接收代理内置 Cookie 忽略列表）、脱敏预览（`audit::capture_request_preview`）、IP/UA/路径原语（`features/`）收敛到库内。vendored OWASP CRS 迁到 `components/shared/security/vendor/owasp-crs/`。

### 可插拔引擎

`engine::DetectionEngine` 把底层检测实现与评分器、边缘编排解耦；`CompositeEngine` 按保守完整度顺序组合多个引擎；`FixtureEngine` 支撑无 `zentinel-modsec` C 依赖（`--no-default-features`）的纯 Rust 单测与基准。`ZentinelEngine` 在 `engine-zentinel` 默认 feature 下封装 `zentinel-modsec` + vendored CRS 4.30，缓存键同时包含 `(active_rule_ids, hard_block_rule_ids)` 防止不同硬拦截配置串缓存，分别收集 `matched_data()` 与 `matched_rules()`。

### 四层证据聚合

全部 256 条 CRS 4.30 规则与补充 XXE/CSRF 规则显式映射到语义组（`semantic_group`）、不交证据家族（`family`）、置信度（`Confidence`）与权重。`DEFAULT_RAW_BLOCK_BOUNDARY = 70`（规则组默认阈值；各规则组可在控制面配置独立原始拦截阈值）：高置信核心规则 70–80，需关联的警告规则 35–40，背景弱信号 10。

- **L1**：每个 `(semantic_group, scope)` 取 `Max`，阻止单条低危规则因多参数命中自累加越线。
- **L2**：家族之间按 `Max` / `CappedSum` / `Sum` 组合，家族内部不叠加。
- **L3**：`weak_signal_budget = 20`，`bg.*` 类低置信信号即便全量命中也不会达到阻断边界。
- **L4**：`score_candidate(u, b) = (u >= b)` 做整型阈值判定，展示分与判定解耦（Anchor `70.0 / 100`，自定义阈值使用对应 `raw_block_boundary` 并标记 `anchor-70-b{n}-crs430-v1`）。

`body_truncated_by_proxy`、`decompressed_truncated`、`skipped_binary`、`findings_truncated`（或 `combinations_enabled` 时的组内 `truncated_instances`）发生时标记 `InspectionStatus::Partial` / `Unsupported` 与 `score_complete = false`，并置空 `display_score`——**残缺请求不给可靠分值**。精确 64 KiB 且未截断的 `text/plain` 结合 `proxy_truncated` 判断，不误标截断。

保护合约编译器（`ProtectionCompiler`）在快照编译期检查每条 `ProtectedPattern` 可达性、`B_protect >= min_np_boundary` 与 `raw_block_boundary` 的可行区间一致性；`AttackEnginePool::compile_with_threshold` 在 `block_threshold <= DEFAULT_RAW_BLOCK_BOUNDARY`（`70`）时继续附带 `crs_default_protected_patterns()`，当规则组显式配置 `block_threshold > 70`（要求多信号关联才拦截）时跳过预设单信号 `b_protect = 70` 硬约束以避免拒绝编译。

### 组合增益与跨请求行为

L4 组合引擎支持 `RequestCooccurrence`、`SameLogicalField`、`CompatibleView`（`compatible_view_groups` 桶匹配）、`OrderedPosition`（线性最小结束偏移 DP），消除无界笛卡尔积并保证正向单调、重复幂等、乱序无关与并行 `merge` 等价；`combinations_enabled = false` 时固定 `B = 0`。

`behavior` 模块只消费独立 `BehaviorSignalKind` 信号（禁用单请求 `display_score`），支持 `DirectIp` / `TrustedProxyClientIp` / `AuthenticatedSubject` / `KeyedTokenDigest` / `SharedNatIp` 身份建模、共享 NAT 降权禁封、多起独立事件门禁、指数时间衰减、时间窗口动作预算降级与有界容量驱逐——**单次请求评分与长期跨请求封禁严格隔离**。

Edge 在 `WafAudit::take_detections` 合并完全部事件后，才给首条攻击防护事件写入 `effective_attack_rule: true`。它只确认预设规则（essential、balanced、strict）在完整评分后实际阻断了请求：主规则 ID 有效，候选与实际动作都为阻断，最终编排也保留了阻断。观察、接管、证据截断、检查失败或缺失的记录省略该字段。次事件保留命中信息，不独立声明请求被阻断。时序引擎据此识别一次主阻断，不累加各条规则的单请求分值。

### 准入调度与缓冲生命周期

`BoundedSecurityExecutor` 对 `spawn_blocking` 采用异步通知 + `CancelToken`，任务退出后在 `worker_done` 释放 `QueuePermit` / `ExecutionPermit` / `BufferReservation`，调用方超时或 Drop `ExecutionHandle` 时迟到结果被丢弃且许可不早泄。`TenantQueueSet` 轮转调度，工作线程包 `catch_unwind` 防 panic 丢线程。

Pingora 0.9.1 的 `ServerSession::finish_body` 会在 `HttpProxy::logging()` 之前对 `Self::Custom(s)` 调 `s.finish()`。因此 `PrebufferedCustomSession::finish` 只委托 `inner.finish_body()` 并保留 `inner`，再在 `ProxyService::logging()` 末尾（`error.is_none()` 时）显式 `finish_custom()`，把底层 `ReusedHttpStream` 经 task-local `REUSED_STREAM_SLOT` 交还 HTTP/1.1 Keep-Alive 池。`finish_custom()` 在 `inner.take()` 前保存 `FinishedSessionSnapshot`，按未读/错误状态显式 `set_keepalive(None)`。

### 签名快照与回滚

`SignedPolicySnapshot` 支持 Ed25519 与 HMAC-SHA256（复用锁死表已有的 `ring` / `sha2` / `hex`，零新增外部 crate），强制校验 19 项 `SnapshotProvenance`、`sequence` 单调防回滚、`Unverified` / `Uncalibrated` 禁止 `Enforce`、影子快照锁定 `Mode::Monitor`、降级回滚需 `RollbackAuthorization`。`canonical_digest` 用 RFC 8785 JCS 规范化字节，消除跨语言序列化差异；`rollback` 校验目标绑定与 `issued_at_unix` 有效期/时钟偏移窗口。

### 校准

`incomplete_beta_pq(a, b, p, q)` 直接接收 `(p, q)`（用 `(-q).ln_1p()` 代替 `(1-p).ln()`），避免 `α = 1e-12` 量级灾难性相消。`plan_acceptance_sample_size` 先二分查找离散临界样本阈值 `n_m` 再在突变点求通过概率，把全表搜索从 18.2 s 降到 0.06 s。`calibrate_np` 先核验全零直接拒绝时的 Clopper-Pearson 上界再报告 `DirectBranchExceededBudget`；未知标签门禁按最坏情况阻塞 `PendingLabelReview` 放行 `Enforce`。

## Alternatives considered

**继续用 CRS 异常评分（阈值 5）**。实现简单、与上游文档一致，但单条 `WARNING` 就能越线，且残缺请求与完整请求同分。四层聚合能同时解决自累加与"分值不可信"两个问题，代价是要维护 256 条规则的语义组映射。

**把 `openflare-security` 留在 `components/edge` 内**。少一个 crate，但检测逻辑无法在无 C 依赖的环境下单测，也无法替换引擎；`FixtureEngine` 与 `--no-default-features` 是真实收益。

**只做单请求评分，不做跨请求行为引擎**。能少一整套状态与驱逐逻辑，但撞库、扫描、共享 NAT 滥用这类攻击在单请求维度上都是"每条都合法"；因此把行为信号严格隔离在独立通道，避免它污染单请求分值。

**对残缺请求照样给分**。管理员会看到一个"看起来正常"的分数，实际只检测了前 64 KiB；宁可置空 `display_score` 并标 `Partial`，也不给不可信的分值。

**由主控根据审计重建预设阻断**。这能省去新增的事件字段，但新主控在重收旧冻结批次时会改变已写事件的投影，导致中断的批次无法按原摘要对账。Edge 仅为新日志生成事实；旧批次缺失该字段时原样重试。

## Consequences

收益：弱特征不再单条致命，强关联仍能组合越线；残缺请求明确标为不完整而不是给一个假分值；检测逻辑可脱离 Pingora 单测（`FixtureEngine`）；快照签名与序号单调把"回滚到旧策略"变成需要显式授权的动作。

代价：256 条规则的语义组/家族/权重映射是人工维护的资产，CRS 升级必须逐条复核；四层聚合 + 组合增益 + 行为引擎叠加后，"为什么这条请求得了 65 分"需要专门的解释路径；`WafAudit` 通过 `#[serde(flatten)] scef: Option<SecurityAudit>` 透出全部 §11.5 字段，`display_score: Option<f64>` 使 `WafAudit` 与 `WafPrecheck` 失去 `Eq` 派生（只保留 `PartialEq`）；Go 端 `protocol.WAFAuditSummary` 用 `*float64` / `*bool` 区分缺失与零值，前端据 `inspection_status` / `raw_block_boundary` 在旧 `anomaly_score / 5` 与新风险指数之间切换。

符合条件的请求只在首事件增加 29 个 JSON 字节。节点名在事件生成后只读，改用 `Box<str>` 后，64 位构建的事件结构仍为 128 字节。批次按序列化后的实际大小切分，密集阻断时单批可容纳的记录数会略减；大于批次目标的单条记录仍单独发送。

已知边界：`max_eval_duration` 在 debug 构建下设为 5 s（release 2 s），因为 libxml2 对 64 KiB XML 做 DOM 解析约需 0.9 s——这是测试可运行性妥协，不是生产预算；校准结论只覆盖离线统计，真实流量下的 NP 边界需要持续采样。
