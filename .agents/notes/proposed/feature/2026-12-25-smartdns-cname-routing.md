# Agent Note: SmartDNS 原生支持外部 CNAME 分流应答

Status: proposed

<!--
  相关参考：
  - 既有 SmartDNS 策略与 JDM 编译：[2026-11-27-smartdns-policy-plane.md](../../implemented/feature/2026-11-27-smartdns-policy-plane.md)
  - 既有全局敏感信息显隐规范：[2026-12-14-global-sensitive-visibility.md](../../implemented/feature/2026-12-14-global-sensitive-visibility.md)
  - 交互原型：[smartdns-cname-routing.html](../../../../docs/design/prototypes/smartdns-cname-routing.html)
-->

## Problem

OpenFlare 面向国际用户，许多场景需要把不同流量灵活分流到**自建 `openflare-edge` 节点**与**外部 CDN / 第三方主机名（CNAME）**——例如：部分地区走外部 CDN（Cloudflare、CloudFront、Fastly 等），其余地区走自建边缘；或晚高峰把部分流量卸载到外部 CDN。

当前 SmartDNS 存在两处限制：

1. **权威引擎不支持返回 `CNAME`**：内嵌 Go 引擎（[embedded_go_dns.go](../../../../internal/apps/openflare/smartdns/embedded_go_dns.go)）与独立 Rust 引擎 `openflare-dns`（[server.rs](../../../../components/dns/src/server.rs)）仅应答 `A` / `AAAA` / `NS` / `SOA`，其他查询类型统一返回空 `NODATA`。
2. **动作节点只能选节点池或返回空记录**：`BranchRouting` 与流程编辑器（`frontend/app/(main)/dns/smartdns/flow-action-fields.tsx`）无法指定一个厂商无关的外部 `CNAME` 目标主机名。

## Proposal

### 1. 产品原则：单一入口、厂商无关、零额外表结构

- **统一收口在 SmartDNS 策略内**：不改动「DNS 解析 → 指向分组」的数据模型与模式枚举，不内置任何特定厂商（如 Cloudflare for SaaS）的专属向导或凭据编排。用户在 **SmartDNS → 调度策略 → 可视化流程编辑器** 中直接决定哪些条件分支返回自建节点 IP、哪些分支返回外部 `CNAME`。
- **复用全部既有条件原语**：区域组、国家/地区、省州、大洲、ASN / ASN 组织、客户端 IP/CIDR、查询时段与查询类型（`A` / `AAAA` / `CNAME`）均无需新语法；默认分支继续保持在末尾。
- **零数据库迁移**：策略的流程图与编译后的 JDM JSON 已持久化在既有策略表中，无需新增表、列或后台定时任务。
- **零新增 HTTP 路由**：复用既有 SmartDNS 策略 CRUD、校验（`/validate`）与决策模拟器（`/simulate`）接口，仅做向后兼容的字段扩展。

交互原型见 [smartdns-cname-routing.html](../../../../docs/design/prototypes/smartdns-cname-routing.html)（自包含单文件 HTML，支持中/英双语切换与浅/深色主题）。

### 2. SmartDNS 双端 `CNAME` 应答与 JDM 扩展

#### 协议与编译（Go）

- [jdm.go](../../../../internal/controlplane/dns/smartdns/jdm.go)：
  - `BranchRouting` 新增可选字段 `CNAME string`（`json:"cname,omitempty"`），与 `NoData`、节点池筛选和 `Backup` 互斥。
  - `FlowNodeData` 新增 `TargetCNAME string`（`json:"target_cname,omitempty"`）。
  - `compileFlowNode`：当 `TargetCNAME` 非空时清空 `Filters` / `Backup` / `NoData`，仅保留可选 `TTL`（范围 `10–86400`，留空继承策略默认值），写入 `request.Pools`。
- [jdm_validate.go](../../../../internal/controlplane/dns/smartdns/jdm_validate.go)：
  - 校验 `CNAME` 为合法 FQDN（剥离首尾空白与结尾点，拒绝协议头、路径、裸 IP、通配符）。
  - 禁止与 `delegation_domain` 自身相等或形成自引用环路。
  - 禁止同时设置 `CNAME` 与 `NoData` / `Backup` / 非空 `Filters`。
- [scoring.go](../../../../internal/controlplane/dns/smartdns/scoring.go)：
  - `SelectionResult` 新增 `RecordType string`（`"A"` / `"AAAA"` / `"CNAME"`）与 `CNAMETarget string`（`json:"cname_target,omitempty"`）。
  - 命中含 `Routing.CNAME` 的分支时跳过节点过滤、4 阶段评分与滞回（hysteresis），直接返回 `{RecordType: "CNAME", CNAMETarget, TTL, BranchScoped: true}`。
  - 若查询名等于委派根域（`Domain == delegation_domain`），按 RFC 1034 拒绝返回 `CNAME`，回落 `NODATA` 并记录告警。

#### Go 内嵌权威 DNS 引擎

- [embedded_go_dns.go](../../../../internal/apps/openflare/smartdns/embedded_go_dns.go)：
  - `handleNonDataQuery` 放行 `dns.TypeCNAME`，让 `A`、`AAAA`、`CNAME` 三类查询进入策略匹配。
  - `resolveAndCacheAddressQuery` 命中 `sel.CNAMETarget != ""` 时返回单条 `&dns.CNAME{Target: dns.Fqdn(sel.CNAMETarget)}`（权威应答，不递归追踪），复用已包含 `qtype` 与 `clientPrefix` 的 L1 缓存键避免串缓存。

#### Rust 独立权威 DNS 引擎（`components/dns`）

- [policy_context.rs](../../../../components/dns/src/policy_context.rs)：`BranchRouting` 新增 `#[serde(default)] pub cname: Option<String>`。
- [engine.rs](../../../../components/dns/src/engine.rs)：`Selection` 新增 `cname_target: Option<String>`，命中 `routing.cname` 时跳过 4 阶段评分与滞回。
- [server.rs](../../../../components/dns/src/server.rs)：
  - `cache_key` 扩展至 `matches!(qtype, RecordType::A | RecordType::AAAA | RecordType::CNAME)`。
  - 非数据查询拦截放宽至允许 `RecordType::CNAME`。
  - 构造 `RData::CNAME(rdata::CNAME(target))` 并写入 `CachedAnswer`（响应 TTL `>= 10`，缓存 TTL 沿用 `clamp(5, 30)`）。

#### 决策模拟器与实例版本提示

- [simulator.go](../../../../internal/apps/openflare/smartdns/simulator.go)：透传 `selection.record_type` 与 `selection.cname_target`，并支持可选模拟时间戳（用于调试查询时段分支，若已有时间参数则直接复用）。
- 在线独立 `openflare-dns` 实例版本检查：在策略包含 `CNAME` 动作时，前端提醒先升级旧版权威实例再启用，避免旧实例忽略未知 `cname` 字段。

### 3. 前端交互设计（仅集中在 SmartDNS 模块）

1. **策略列表与新建模板选择**（`frontend/app/(main)/dns/smartdns/policy-list.tsx` / `policies-tab.tsx`）：
   - 策略表增加紧凑 `CNAME` 标识徽章，直观区分「含外部 CNAME 分支」与「纯自建节点」策略。
   - 「新建策略」提供轻量的初始模板选择：
     - **空白可视化流程**
     - **按区域分流（边缘节点 / 外部 CNAME）**
     - **指定区域走外部 CNAME，其余走边缘节点**
     - **晚高峰时段卸载至外部 CNAME**
   - 存在旧版 `openflare-dns` 在线实例时显示非阻塞警告条，引导前往实例页升级。
2. **可视化流程编辑器**（`frontend/app/(main)/dns/smartdns/flow-action-fields.tsx` / `flow-node.tsx` / `flow-graph.ts` / `policy-flow-editor.tsx`）：
   - 动作节点「应答结果」下拉框新增第 3 项：**返回外部 CNAME**（与「返回节点 IP」「返回无记录（NODATA）」并列）。
   - 选中「返回外部 CNAME」后，仅展示两项表单：**目标主机名（`target_cname`）** 与 **可选 TTL（10–86400 秒）**，隐藏节点池、权重、主备与过载设置。
   - 目标主机名下方提供简洁的通用提示：若指向带代理的 CDN（如 Cloudflare for SaaS、CloudFront、Fastly 等），请提前在目标侧完成主机名接入与 TLS 证书激活，避免切换后出现握手失败。
   - 流程校验（`校验决策流`）同步高亮非法 FQDN、与委派域自引用冲突等错误。
   - 画布动作节点直接显示 `CNAME → target.example.net · TTL 60s` 及标识标签。
3. **决策模拟器**（`frontend/app/(main)/dns/smartdns/simulator-drawer.tsx`）：
   - 查询类型支持 `A` / `AAAA` / `CNAME`。
   - 命中外部 `CNAME` 分支时，明确展示 `RCode: NOERROR`、`CNAME` 目标与 TTL、命中分支链路与可复制的 `dig` 验证命令。
   - 查询委派根域（如 `sdns.example.com`）时，提示 RFC 1034 限制并返回 `NODATA`。
4. **指向分组下拉微调（可选）**：
   - 既有 `DNS 解析 → 指向分组` 中 `SmartDNS` 模式的策略下拉项旁，可附加 `[CNAME]` 小标签，不新增任何模式或表单字段。
5. **国际化**：同步更新 `frontend/messages/fragments/` 下 `zh-CN`、`en`、`ru` 三语文件并执行合并脚本；测试定位统一使用 `data-testid`。

### 4. 实施阶段

1. **阶段 1（Go + Rust 双端引擎）**：扩展 `jdm.go`、`jdm_validate.go`、`scoring.go`、`embedded_go_dns.go`、`simulator.go` 及 `components/dns/src/{policy_context,engine,server}.rs`，补齐双端同源单测。
2. **阶段 2（SmartDNS 前端与模板）**：扩展动作编辑器、画布节点、新建模板选择器、策略列表徽章、实例版本提示与决策模拟器，同步三语 i18n 并补齐 Vitest 单测。
3. **阶段 3（文档与收尾门禁）**：更新 `docs/guide/smartdns.md`、`docs/design/smartdns-design.md`、`docs/reference/mcp-cli-support.md`、`docs/changelog/index.md`，就地同步 [2026-11-27-smartdns-policy-plane.md](../../implemented/feature/2026-11-27-smartdns-policy-plane.md)，将本笔记流转为 `implemented`。

### 5. 后续可选增强（不纳入首期）

- 节点池耗尽或全过载时自动回落至外部 `CNAME`（在 `BackupPool` 之外支持 `fallback_cname`）。

## Alternatives considered

- **在「DNS 解析 → 指向分组」增加「国内外分流」模式并自动编排 Cloudflare for SaaS（已否决）** — 虽然可减少 Cloudflare 用户的手工 TXT 步骤，但该设计绑定了单一厂商（Cloudflare）与单一地域预设（国内/国外），在国际化产品中显得局限且侵入指向分组模型，还需要新增 17 个数据库字段、2 条迁移、2 个新接口与定时巡检任务，维护成本远高于收益。
- **在 AliDNS / DNSPod 指向适配器扩展多线路同步（已否决）** — 仅适用于域名托管在阿里云 DNS 或腾讯云 DNSPod 的用户，不适用于国际用户的 Cloudflare / Route 53 / Porkbun / Namecheap 等托管商。

## Acceptance criteria

1. `go test ./internal/controlplane/dns/... ./internal/apps/openflare/smartdns/...` 覆盖合法/非法 `CNAME` 目标、委派根域拦截、互斥校验、`A`/`AAAA`/`CNAME` 查询、缓存隔离与模拟器输出。
2. `cargo test --locked --manifest-path components/dns/Cargo.toml` 验证 Rust 端与 Go 端对同一份含 `cname` 的 JDM JSON 产生一致的 `CNAME` 应答与 TTL。
3. `cd frontend && pnpm check:test-locators && pnpm check:i18n` 与相关 Vitest 单测通过，覆盖模板创建、分支增删重排、CNAME 动作表单校验、画布节点展示与模拟器 `CNAME` 结果。
4. `make ai-guidance-check`、`make swagger`（如涉及 DTO 注解变更）与 `make code-check` 通过；无需新增数据库迁移。

## Risks

- **旧版 `openflare-dns` 实例忽略 `cname` 字段**：未升级的独立实例会按旧逻辑返回节点 IP 或 `NODATA`，须在控制台提示并先升级实例再启用含 `CNAME` 分支的策略。
- **目标 CDN 未提前登记域名或证书未生效**：SmartDNS 只负责 DNS 应答，不会代管第三方 CDN 的主机名与证书；需在动作表单内联提醒用户在切换前先完成目标侧接入。
- **委派根域限制（RFC 1034）**：根域不能返回 `CNAME`，需在校验与运行时明确拒绝并回落 `NODATA`，引导仅对子域名路由生效。
- **跨缓存层与递归 DNS 行为差异**：未携带 ECS 的递归解析器按解析器 IP 归属命中分支，文档与模拟器提示需说明该行为。
