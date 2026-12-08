# 2026-12-08 WAF OWASP CRS 4.30 异常评分、预设分层、UA 正则统一与全局白名单收敛

## 问题与架构归因

1. **单规则即刻拦截取代了 OWASP CRS 异常评分机制**
   - 先前 `attack.rs` / `crs.rs` 对匹配规则按“任一非 observe 规则即 blocked”判定，缺少 `tx.inbound_anomaly_score_pl1..4` 累加与阈值控制，导致单条 `WARNING`/`NOTICE` 类弱特征直接阻断请求，且无法对多条关联低分信号协同判定。
   - **修复**：`crs.rs` 编译期启用 CRS `anomaly` 累加（`CRITICAL=5`、`ERROR=4`、`WARNING=3`、`NOTICE=2`，总分阈值 `ANOMALY_BLOCK_THRESHOLD = 5`），同时对 `Observe` 分类与单规则通过 `strip_inbound_anomaly_score()` 剥离 `setvar:tx.*inbound_anomaly_score_pl*` 动作，确保观察项仅记审计、不贡献阻塞分。
2. **基础/均衡预设映射与自研补丁规则结构失衡**
   - 部分 CRS 类别缺少基础档（`Essential`）覆盖、部分宽泛正则误伤正常富文本，且保留了与真实 CRS 重复或易产生误报的自定义 `11xxx` 规则（`xxe`/`asp_injection`/`csrf` 分类）。
   - **修复**：升级 `zentinel-modsec` 至 `v0.17.0`；重构 `Essential` / `Balanced` / `Strict` 预设集合（含 `libinjection` 规则 `942100`/`941100`、`malicious_upload` `920120`/`920121`、`malformed_http` 协议完整性检查，以及整合后的 `generic_injection` 15 个活跃分类）；保持 `921150`（`ARGS_NAMES` 换行，易受 `zentinel-modsec` 将 `text/plain` 多行正文回退解析为 `ARGS_NAMES` 误触发）与 `932340`（`64 KiB` 截断边界 `\nSu` 误命中无参命令）仅在 `Strict` 启用；移除 `11xxx` 与 `csrf_context()` 并保留控制面读取与快照编译时的旧分类/旧规则 ID 兼容剥离。
3. **`ua_check` 跨端语法割裂与机器人伪装分类倒置**
   - 前端输入与控制面编译沿用旧式 Lua/子串语义，与用户预期的 RE2 正则不匹配；Edge `classify_browser` / `classify_os` 在浏览器/OS 之后才检出机器人关键词，导致带 Chrome 伪装前缀的爬虫绕过 `block_bots`。
   - **修复**：在控制面抽取共享 RE2 标准化与校验辅助 `compileEdgeRegex()` 复用于全局白名单与 `ua_check`；前端校验拒绝零宽断言与反向引用；Edge 将 `custom_ua_patterns` 编译为 `RegexSet` 并在浏览器/OS 判定之前先识出 `bot`/`spider`/`crawler`/`slurp` 类 UA。
4. **全局请求白名单越权免除前序访问控制、正则未整段锚定**
   - 此前白名单在所有 WAF 规则图执行前直接放行，连带绕过 IP 封禁、地理封锁、UA 检查与 PoW；路径正则未强制整段锚定，易因未写 `^...$` 发生前缀/子串意外匹配。
   - **修复**：仅将白名单豁免收敛至 `execute_graph` 的 `CompiledNode::Attack(_)`（及对应的攻击面请求体检测跳过），其余访问控制节点严格生效；Edge 对 `WhitelistPath::Regex` 统一以 `\A(?:...)\z` 编译并补齐端到端冒烟与单元测试。

## 关键文件

- Edge：`components/edge/src/policy/attack/crs.rs`、`components/edge/src/policy/attack.rs`、`components/edge/src/policy/waf.rs`、`components/edge/src/policy/mod.rs`
- 控制面：`internal/apps/openflare/waf/{attack_groups,request_whitelist,graph_validate,graph_compile,graph_types,attack_rule_ids_generated}.go`
- 前端：`frontend/app/(main)/attack-protection/`、`frontend/app/(main)/waf/rules/editor/components/{node-properties,graph-validation}.ts*`、`frontend/messages/fragments/{attack,security}.{zh-CN,en,ru}.json`
- 文档与测试：`components/edge/tests/{smoke_harness,runtime_smoke,request_body_matrix}.py`、`docs/{guide,en/guide,design,en/design,changelog}/`

## 验证

- Edge 单元测试（`cargo test --manifest-path components/edge/Cargo.toml --locked`）、Clippy、Edge Python 冒烟测试与请求体矩阵；
- Go 测试（`go test ./...`）、Frontend `format:check` / `check:i18n` / `tsc --noEmit` / `lint` / `vitest run` / `pnpm build`。
