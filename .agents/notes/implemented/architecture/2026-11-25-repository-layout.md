# Agent Note: 仓库布局与组件目录收口

Status: implemented

## Problem

仓库经历过从 OpenResty 到 Pingora 的迁移，留下两类结构包袱：`edge/pingora/*` 多一层历史嵌套；四个独立 Rust 运行时组件（`compute/`、`dns/`、`edge/`、`tunnel/`）与跨组件共享目录（`shared/`）平铺在根目录，与 Go 控制面的 `cmd/` / `internal/` / `pkg/` 混在一起。内部研发脚本与对外发布脚本也都在 `scripts/`，导致"哪些脚本是公开契约"无法回答。

## Decision

### 根模块保持不动

`go.mod` / `go.sum` 留在仓库根，使 `go test ./...`、CodeQL autobuild 与导入 `internal/` 的工具无需模块边界变通。`cmd/`、`internal/`、`pkg/`、`api/`、`tests/` 同样留在根目录，遵循 Go 标准布局。

**公开契约路径不变**：`scripts/{install,update,uninstall}-*.sh`、`scripts/fetch-openflare-data.sh`（取代已退役的 `scripts/fetch-agent-geoip-mmdb.sh` 与 `scripts/fetch-netintel-dbs.sh`，详见 [统一外部资源下载器](2027-01-02-unified-fetch-resource.md)）、`config/clickhouse/performance.xml`、`config.example.yaml`、`.env.example` 与既有 `docs/` 路由保持原路径，因为它们是 raw GitHub URL 安装脚本与部署文档的入口。

### 独立组件收口到 `components/`

`compute/`、`dns/`、`edge/`、`tunnel/` 与 `shared/` 迁入 `components/`：`components/compute/`、`components/dns/`、`components/edge/`、`components/tunnel/`（`openflare-relay`、`openflared`、`common`）、`components/shared/`（`compute-call/`、`probe/`、`rathole-client/`、`edgeassets/`）。

各 Rust 组件**保持独立 `Cargo.toml` 与 `Cargo.lock`，不合并为单一 workspace**：`edition` 与依赖版本不同（`dns` 为 `edition = "2024"`），Docker `sparse-checkout` 需要最小构建上下文，各自维护独立 `--locked` 发行线。

`components/shared/edgeassets` 继续作为根 Go 模块 `github.com/Rain-kl/OpenFlare/components/shared/edgeassets` 与 Rust/前端预览的单一真相源（`//go:embed` 品牌标、PoW 模板、站点认证页）。依赖方向维持"控制面/前端 → Edge 静态资产"，数据面不反向依赖 `internal/`。

内部打包脚本 `scripts/package-openflare-compute.sh` 迁到 `tools/packaging/`，对齐 `tools/`（内部研发与打包）vs `scripts/`（对外发布契约）的边界。

### 历史嵌套展平

`edge/pingora/*` 提升为 `edge/*`（后来的 `components/edge/*`），这是 OpenResty 迁移的历史遗留。同步更新 `Makefile`、`Dockerfile.edge`、`.dockerignore`、三条 Edge 工作流（含 canary diff 过滤与 OWASP CRS 许可证路径）与中英文设计与 CLI 文档。Rust include 路径随之变为 `edge/src/policy/* → ../../../shared/edgeassets/*`。

### 迁移带来的 CI/Docker 修正

`docker/Dockerfile.flared` 与 `Dockerfile.relay` 补 `COPY components/shared/rathole-client/`（此前 `tunnel/flared` 已路径依赖但 Dockerfile 漏拷）；`.dockerignore` 把零散 `*/target/` 收口为 `**/target/`；Compute 与 Tunnel 工作流补 `components/shared/*` 与打包脚本的路径监听；Edge 工作流的 canary diff 过滤收敛为 Edge 实际依赖目录（移除不相关的 `rathole-client/` 误触发）；修正 `attack.rs` 单测中 `include_str!` 的相对深度。

## Alternatives considered

**合并为单一 Cargo workspace**。能统一依赖版本与构建缓存，但 `dns` 的 `edition = "2024"` 与各组件的依赖版本差异会让统一锁版本变成长期摩擦，且 Docker 的最小构建上下文会被 workspace 拉大。

**把 `go.mod` 移到 `backend/` 子目录**。布局更"干净"，但会让 `go test ./...` 只覆盖子目录，CodeQL autobuild 与导入 `internal/` 的工具都需要变通。

**把 `scripts/` 全部收进 `tools/`**。内部结构统一，但安装脚本的 raw URL 是公开契约，改路径会让所有已发布的安装命令失效。

**保留 `edge/pingora/` 嵌套**。少改 20 多个文件引用，但会让"Edge 的根目录到底是哪一层"持续成为新人第一个疑问。

## Consequences

收益：控制面与数据面在根目录上有清晰分区；`scripts/` 的公开契约与 `tools/` 的内部工具边界明确；`edgeassets` 单一真相源让 Go、Rust 与前端预览读同一份文件，无拷贝/同步步骤。

代价：一次涉及 30+ 文件的机械迁移，`Makefile`、Dockerfile、`.dockerignore`、工作流、文档与 Rust include 路径都要同步；迁移中漏掉任何一处 `COPY` 或路径监听，都表现为 CI 在特定架构上构建失败而不是本地可复现。

验证：`make swagger`、`make license-check`、攻击规则生成检查、自动化目录检查通过；`go build ./...` 与相关 `go test` 通过；`cargo test --locked`（Edge 48 项）与 `runtime_smoke.py` 通过；前端 `generate-pow-assets --check`、i18n、`tsc`、ESLint 与 Fumadocs 构建通过；`make code-check` 停在既有的 golangci-lint 存量（83 项，均在本次未触碰的文件），无一项指向迁移或新增代码。
