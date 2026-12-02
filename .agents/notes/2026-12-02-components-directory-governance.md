# 2026-12-02: `components/` 目录收口与根目录层级治理

## 背景与决策

1. **统一收口独立运行组件与跨组件共享目录至 `components/`**：
   - 将根目录平铺的四个独立 Rust 运行时组件 `compute/`、`dns/`、`edge/`、`tunnel/` 以及跨组件共享目录 `shared/`（`compute-call/`、`probe/`、`rathole-client/`、`edgeassets/`）统一迁入 `components/`：
     - `components/compute/`（`openflare-compute`）
     - `components/dns/`（`openflare-dns`）
     - `components/edge/`（`openflare-edge`）
     - `components/tunnel/`（`openflare-relay`、`openflared`、`common`）
     - `components/shared/`（`compute-call/`、`probe/`、`rathole-client/`、`edgeassets/`）
   - 各 Rust 组件维持独立 `Cargo.toml` 与 `Cargo.lock`，不强行合并为单一 Cargo workspace，以保留各自不同的 `edition`/依赖版本（如 `dns` 为 `edition = "2024"`、`edge`/`tunnel`/`compute` 依赖版本各异）、Docker `sparse-checkout` 最小构建上下文与独立 `--locked` 发行线。
   - `components/shared/edgeassets` 继续作为根 Go 模块 `github.com/Rain-kl/Wavelet/components/shared/edgeassets` 与 Rust/前端预览的单一真相源；依赖方向维持「控制面 / 前端 → Edge 静态资产」，数据面不反向依赖 `internal/`。

2. **保持 Go 控制面根模块与外部公开契约稳定**：
   - 保持 `go.mod`、`go.sum`、`cmd/`、`internal/`、`pkg/`、`api/`、`tests/` 位于根目录，遵循 Go 标准布局并确保根 `go test ./...`、CodeQL `autobuild` 与 Swagger 生成器无感工作。
   - 保持 `scripts/`（对外 raw GitHub URL 安装/更新/卸载/DB 拉取脚本）、`config/`（`clickhouse/performance.xml`）、`docker-compose.yaml`、`config.example.yaml`、`.env.example` 原路径不变。
   - 将仅由 `Makefile` 与 Compute CI 调用的内部打包脚本 `scripts/package-openflare-compute.sh` 迁至 `tools/packaging/package-openflare-compute.sh`，对齐 `tools/`（内部研发与打包脚本）vs `scripts/`（对外发布契约脚本）的边界。

3. **同步修正既有 CI / Docker 依赖遗漏**：
   - `docker/Dockerfile.flared` 与 `docker/Dockerfile.relay` 补齐 `COPY components/shared/rathole-client/ /build/shared/rathole-client/`（此前 `tunnel/flared` 已路径依赖 `../../shared/rathole-client` 但 Dockerfile 漏拷）。
   - `.dockerignore` 将零散的 `*/target/` 统一收口为 `**/target/`（补齐此前遗漏的 `compute/target/` 等产物目录）。
   - `test-openflare-compute.yml` 与 `build-release-openflare-compute.yml` 补充 `components/shared/rathole-client/**` 与 `tools/packaging/package-openflare-compute.sh` 路径监听。
   - `build-release-openflare-tunnel.yml` 的 canary diff 过滤补充 `components/shared/compute-call/`、`components/shared/rathole-client/` 与 `scripts/*-{openflare-relay,openflared}.sh`。
   - `build-release-openflare-edge.yml` 在 `main` 预热检查补充 `components/shared/compute-call/Cargo.toml`，在 `canary` diff 过滤收敛为 Edge 实际依赖目录（移除不相关的 `rathole-client/` 误触发）。
   - 修正 `components/edge/src/policy/attack.rs` 单测中 `include_str!` 引用 `frontend/lib/openflare/attack-rule-catalog.generated.json` 的相对深度（`../../../` → `../../../../`）。
   - 同步更新中英文设计文档与 CLI/致谢/部署文档（保留带 pinned commit SHA 的历史 GitHub blob 链接原样）。

## 验证记录

- Go：`go build ./...`、`go test ./internal/openflare/edgeconfig/... ./cmd/... ./internal/router/... ./tests/integration/...`、`golangci-lint run ./internal/openflare/edgeconfig/... ./components/shared/edgeassets/...`（0 issues）、`generate-automation-catalog -check`、`generate-attack-rule-ids.mjs --check`、模型层无 `db.DB`/`db.Redis` 守卫均通过。
- 前端（`frontend/`）：`node scripts/generate-pow-assets.mjs --check`、`pnpm check:i18n`、`pnpm exec tsc --noEmit --jsx preserve`、`npx eslint scripts/generate-pow-assets.mjs --max-warnings 0`、`pnpm format:check` 均通过。
- Rust（`--locked`）：
  - `components/dns`：8/8 通过
  - `components/compute`：2/2 通过
  - `components/tunnel`：18/18 通过（`openflare-relay` 2、`openflare-tunnel-common` 11、`openflared` 3、`e2e_tunnel` 2）
  - `components/edge`：65/65 通过
  - `components/shared/probe`：23/23 通过
  - `components/shared/compute-call`（`--all-features`）：2/2 通过
  - `components/shared/rathole-client`：2/2 通过
- 脚本与配置：`bash -n`（`tools/packaging/package-openflare-compute.sh` 与 `scripts/*.sh`）、`sh -n`（`docker/entrypoints/*.sh`）、所有 `.github/workflows/*.yml` / `.github/actions/*/action.yml` / `docker-compose.yaml` YAML 解析、`docker compose config -q` 及全部 `docker/Dockerfile*` `COPY` 源路径存在性校验均通过。
