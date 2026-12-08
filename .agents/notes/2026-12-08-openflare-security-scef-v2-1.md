# 2026-12-08: `openflare-security` 抽离与 SCEF v2.1 P0 落地笔记

## 背景与架构分层

1. **`openflare-security` (`components/shared/security/`) 独立公共库**
   - 职责严格聚焦单请求安全特征提取、归一化、引擎适配与证据评分（不含 Pingora 代理、DAG 图编排、PoW 接管或站点路由状态）。
   - `openflare-edge` 在 `policy/waf.rs` 保留 DAG 节点编排与 `RequestWhitelist` 调度，安全检测、有界正文解压与前缀闭合（`normalize/body.rs`）、CSRF 上下文（`normalize/csrf.rs` 接收代理内置 Cookie 忽略列表）、脱敏请求预览（`audit::capture_request_preview`）、IP/UA/路径原语（`features/`）统一收敛到 `openflare-security`。
   - 原 `components/edge/vendor/owasp-crs/` 迁移至 `components/shared/security/vendor/owasp-crs/`，并同步更新 `docker/Dockerfile.edge`、`.github/workflows/*edge*.yml` 及 `Makefile`。

2. **可插拔策略模式 (`DetectionEngine` / `CompiledDetector`)**
   - `engine::DetectionEngine` 将底层检测实现与 SCEF 评分器、边缘编排解耦；`CompositeEngine` 支持按保守完整度顺序组合多个引擎，`FixtureEngine` 支撑无 `zentinel-modsec` C 依赖（`--no-default-features`）的纯 Rust 单测与基准验证。
   - `engine::zentinel::ZentinelEngine` 在 `engine-zentinel` 默认 feature 下封装 `zentinel-modsec` + vendored OWASP CRS 4.30，缓存键同时包含 `(active_rule_ids, hard_block_rule_ids)` 防止不同硬拦截配置串缓存，并分别收集 `matched_data()` 与 `matched_rules()`。

3. **SCEF v2.1 P0 四层证据聚合法 (`scoring/` + `attack/topology_crs.rs`)**
   - 全部 256 条 CRS 4.30 及补充 XXE/CSRF 规则显式映射至语义组（`semantic_group`）、不交证据家族（`family`）、置信度（`Confidence`）与权重（`DEFAULT_RAW_BLOCK_BOUNDARY = 70`，高置信核心规则 `70-80`，需关联警告规则 `35-40`，背景弱信号 `10`）。
   - **L1 (`Max` per `(semantic_group, scope)`)**：彻底阻止单条低危规则因多参数命中而自累加越线（如 `942432`）。
   - **L2 (Disjoint families: `Max` / `CappedSum` / `Sum`)** 与 **L3 (`weak_signal_budget = 20`)**：`bg.*` 类低置信信号即便全量命中也不会达到阻断边界 `70`。
   - **L4 (`score_candidate(u, b) = (u >= b)`，展示Anchor `70.0 / 100`)**：整型阈值判定与浮点展示映射解耦；当 `body_truncated_by_proxy`、`decompressed_truncated`、`skipped_binary`、`findings_truncated`（或 `combinations_enabled = true` 时的组内 `truncated_instances`）等发生时标记 `InspectionStatus::Partial`/`Unsupported` 与 `score_complete = false` 并置空 `display_score`，避免对残缺请求误标可靠分值；对精确 `64 KiB` 且未截断的 `text/plain` 载荷结合 `proxy_truncated` 判断，不误标截断。
   - 保护合约编译器（`ProtectionCompiler`）在快照编译期检查每条 `ProtectedPattern` 可达性、`B_protect >= min_np_boundary` 以及与 `raw_block_boundary` 的可行区间一致性。
   - `runtime_smoke.py` 的 `_verify_cache_and_hot_reload` 在测试完 `read_timeout: 1` 后须恢复 `policy`（`read_timeout: 30`），防止后续调试构建下大体积 XML 请求体 Matrix 测试误撞 1 秒上游读超时。

## 契约同步与兼容经验

- `WafAudit` 通过 `#[serde(flatten)] pub scef: Option<SecurityAudit>` 在不破坏既有 `action`/`reason`/`anomaly_score`/`rules`/`request` 字段及 `Observe` 模式不序列化 `anomaly_score` 的前提下透出全部 §11.5 字段；因 `display_score: Option<f64>`，`WafAudit` 与 `WafPrecheck` 取消 `Eq` 派生（保留 `PartialEq`）。
- Go 端 `protocol.WAFAuditSummary` 新增 `omitempty` SCEF 字段并使用 `*float64`/`*bool` 区分缺失与零/假值；前端 `AttackLogDetails` 据 `inspection_status !== undefined || raw_block_boundary !== undefined` 自动在历史 `anomaly_score / 5` 与新版风险指数/证据权重/完整度展示间切换。
- `tools/codegen/swagger.sh` 依赖 `swag`，在本环境位于 `/root/go/bin`，运行 `make swagger` 时需确保 `$GOPATH/bin` 在 `PATH` 中。

## 后续阶段落地经验（Stage 2 – Stage 4）

4. **四层准入调度与 Pingora 前置 WAF 缓冲生命周期 (`admission.rs` + `proxy/prebuffer.rs`)**
   - Pingora `0.9.1` 的 `ServerSession::finish_body` 会在 `HttpProxy::logging()` 之前对 `Self::Custom(s)` 调用 `s.finish()`。因此 `PrebufferedCustomSession::finish` 必须仅委托 `inner.finish_body()` 并保留 `inner`，再于 `ProxyService::logging()` 末尾（当 `error.is_none()` 时）显式调用 `finish_custom()`，将底层 `ReusedHttpStream` 通过 task-local `REUSED_STREAM_SLOT` 交还 HTTP/1.1 Keep-Alive 连接池。
   - `BoundedSecurityExecutor` 对 `tokio::task::spawn_blocking` 采用异步通知 + `CancelToken`，并在任务退出后于 `worker_done` 释放 `QueuePermit` / `ExecutionPermit` / `BufferReservation`，确保调用方超时/Drop `ExecutionHandle` 时迟到结果被丢弃且许可不早泄。
   - Debug 构建下 `libxml2` 对 64 KiB XML 做 DOM 解析约需 `~0.9s`，故 `SecurityRuntime::new()` 在 `cfg!(debug_assertions)` 将 `max_eval_duration` 设为 `5s`（Release 为 `2s`），防止慢测试误撞 `FailOpen` 超时。

5. **离线统计校准、签名策略快照与多模型调参 (`calibration/` + `snapshot.rs`)**
   - `incomplete_beta_pq(a, b, p, q)` 直接接收 `(p, q)`（使用 `(-q).ln_1p()` 代替 `(1-p).ln()`），避免 $\alpha = 10^{-12}$ 量级的灾难性相消；`plan_acceptance_sample_size` 先通过 `O(log N)` 二分查找离散临界样本阈值 $n_m = \min\{n : I_\alpha(m+1, n-m) \ge 1-\gamma\}$ 再在突变点求通过概率 $P_{\text{pass}}$，将全表搜索耗时从 `18.2s` 降至 `0.06s`。
   - `calibrate_np` 先核验全零直接拒绝时的 Clopper-Pearson 上界 `zero_direct_upper > alpha_direct` 再报告 `DirectBranchExceededBudget`，避免样本量不足被误判为预算超限；未知标签门禁（`evaluate_acceptance_gate`）按最坏情况阻塞 `PendingLabelReview` 放行 `Enforce`。
   - `SignedPolicySnapshot` 支持 `Ed25519` 与 `HMAC-SHA256`（统一依赖锁死表既有 `ring`、`sha2`、`hex`，零新增外部 crate），强制校验 19 项 `SnapshotProvenance`、`sequence` 单调防回滚、`Unverified/Uncalibrated` 禁止 `Enforce`、影子快照锁定 `Mode::Monitor`，以及需 `RollbackAuthorization` 的降级回滚；`calibration::tuner` 提供 Beta 平滑 $\ln LR(E)$ 权重推荐及同 NP FPR 预算的 5+ 模型受控消融对比。

6. **SCEF P2 L4 组合增益与独立跨请求行为风险引擎 (`scoring/` + `behavior/mod.rs`)**
   - L4 组合引擎支持 `RequestCooccurrence`、`SameLogicalField`、`CompatibleView`（通过 `compatible_view_groups` 桶匹配）与 `OrderedPosition`（线性最小结束偏移 DP），消除无界笛卡尔积并严格保证正向单调性、重复幂等、乱序无关与并行 `merge` 等价；`combinations_enabled = false` 时固定 $B = 0$，且共享谓词 `relation_satisfied` 同步复用在 `ProtectionCompiler::matched_patterns`。
   - `behavior` 模块通过仅消费独立 `BehaviorSignalKind` 信号（禁用单请求 `display_score`）、支持 `DirectIp`/`TrustedProxyClientIp`/`AuthenticatedSubject`/`KeyedTokenDigest`/`SharedNatIp` 身份建模、共享 NAT 降权禁封、多起独立事件门禁、指数时间衰减、时间窗口动作预算降级与有界容量驱逐，彻底隔离单次请求评分与长期跨请求封禁。

## 审阅加固与稳定性/性能优化（2026-12-09）

7. **快照治理解耦、并发调度与解析边界收敛**
   - **边缘持久化快照治理与 FailClosed 优先**：将 `SnapshotRegistry` 提升为 `SnapshotStore` 持久成员并在 `open`/`recover_latest`/`commit` 上下文中执行 `sync_snapshot_registry` 单调序号防降级与完整性检查；`CompiledWaf` 为签名快照与影子候选透传各自的 `ResourceLimits.to_inspection_budget()`；`waf.rs` 引入 `merge_audit`（按阻塞状态/SCEF 原始分/规则数优选）与全组聚合 `failure_decision`（任一后续 `FailClosed` 策略不可被早期 `FailOpen` 节点掩盖），`ZentinelEngine::shared()` 与 `SHARED_CRS_SOURCE`/`SHARED_CATALOG` 在全局热重载之间复用编译期 CRS 规则资产。
   - **RFC 8785 JCS 规范化签名与回滚时效**：`PolicySnapshotPayload::canonical_digest` 改用基于 RFC 8785 §3.2.3 的 `write_jcs_value` 输出规范化字节，消除跨语言序列化差异；`SnapshotRegistry::rollback` 校验目标绑定与 `issued_at_unix` 有效期/时钟偏移窗口，`rollback_message` 改为单 `\0` 分隔字节构造。
   - **`PrebufferedCustomSession` 与准入生命周期修复**：`finish_custom()` 在 `self.inner.take()` 前保存 `FinishedSessionSnapshot` 并按未读/错误状态显式调用 `inner.set_keepalive(None)`，避免错误响应路径引发 `logging()` 崩溃或脏连入池；`BufferReservation` 延后随重放读取与 `drain_request_body`/`finish_custom` 逐步缩容释放；`OwnedWafSnapshotInput` 改用 `Arc` 消除 worker 提交二次深拷贝；影子评估按 `inspected_body = has_body && !precheck_completed` 对齐真实可读正文状态。
   - **报文修复防绕过与调度器公平性**：`prepare_body` 先对解压后超 `limit` 正文截断并置位 `decompressed_truncated`，且仅在 `truncated_input` 为真时执行截断 JSON/XML/纯文本修复（并对齐 `max_body_bytes.min(max_decompressed_bytes)`）；`BoundedSecurityExecutor` 拆分 `TenantQueueSet` 轮转调度与 `WorkerPool` 引用计数关闭，在工作线程包装 `catch_unwind` 防止 panic 丢线程；`ScefAggregator` 按完整 `EvidenceInstance` 先去重再计数且将 L4 组合重算收敛至 `finalize()`，`PolicyEvaluator::evaluate` 在无命中无硬阻断请求走零分配快速路径；`evaluate_acceptance_gate` 补齐按 `stratum` 分层独立门禁，校准 `betacf`/`calibrate_np` 分别扩大收敛上限并改用 `select_nth_unstable_by_key`，`behavior` 补齐多相关性去重窗口、乱序事件隔离与有界样本驱逐。
