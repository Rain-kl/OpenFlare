# MCP 与 CLI 自动化契约精简与稳健收敛

OpenFlare 原自动化契约全量暴露 242 个操作，导致 MCP `tools/list` 上下文膨胀且 CLI 子命令树过于零碎。本次采用稳健收敛方案，在不破坏 28 个 OAuth Scope 契约与现有静态类型约束的前提下，将共享契约从 242 个收敛为 **94 个 MCP 工具（43 read / 51 write）** 与 **53 个 CLI 契约命令**（含 **41 个仅 MCP 操作**，外加 **6 个 CLI 本地扩展命令** `auth login/logout`、`operations list/describe`、`compute pack/verify`）。

## 契约与传输拆分

- **`transports` 双端解耦**：在 `internal/automationcontract/contract.go`、`tools/codegen/generate-automation-catalog/main.go`、`internal/apps/openflare/automation/transports.go` 与 `cmd/openflare/main.go` 中引入 `transports` 字段（默认 `["cli","mcp"]`，高频但结构化编排属性强或偏重长尾的域标为 `["mcp"]`），并通过 `SupportsCLI()` / `SupportsMCP()` 过滤 `RegisterAPI`、`listOperations`、MCP 工具注册与 CLI 命令树。
- **去除冗余输出 Schema 与零参容错**：`mcpServer` 在 MCP `tools/list` 注册阶段不再注入 `OutputSchema`；`JSONInput` 在操作全部参数均为可选且客户端传入 JSON `null` 时按 `{}` 处理，避免无参或全选填列表工具调用报类型错误。
- **静态 Schema 与幂等保留**：同一资源的读/详情、创建/更新、同类控制动作保持显式强类型参数与合并端点（如 `openflare_site_update`、`openflare_node_list`、`openflare_node_control`、`openflare_origin_save`、`openflare_waf_attack_logs` 等），避免退化为非类型化的 `action + payload` 通用包；写端点沿用现有 `Idempotency-Key` 与敏感凭据不出控制面原则（生成引导命令/安装脚本、查看/轮换凭据与高危密钥导出归还 Web 控制台）。

## 文档台账与阅读栏排版修复

- **全量历史对照台账**：`docs/reference/mcp-cli-support.md` 保留全部 **242 个原始基线接口**，在原行直接标注当前状态（`MCP + CLI`、`仅 MCP`、`已合并 → openflare_xxx`、`已移除（归还控制台）`），并为新增命名的 22 个聚合操作补充独立行（共计 264 条记录），便于后续排查控制面新接口覆盖度时区分「主动退役/合并」与「遗漏覆盖」。
- **文档表格排版收敛**：在 `docs/components/mdx.tsx` 为 Markdown `table` 增加 `DocsTable` 横向滚动虚线容器，在 `docs/app/global.css` 为 `.prose .docs-table` 补充表头不折行、代码块安全断行与等宽数字规则，并将支持矩阵从宽表收敛为 4 列布局。
- **开发技能对齐**：在 `.agents/skills/of-new-api/SKILL.md` 与 `.agents/skills/of-api-design-principles/` 中补充新建接口进入「Web 控制台独占 / 仅 MCP / MCP + CLI」的三层准入原则与文档同步门槛。
