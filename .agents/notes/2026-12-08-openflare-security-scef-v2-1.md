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
