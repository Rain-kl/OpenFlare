# 2026-12-02: P0 / P1 CI 门禁补齐、仓库卫生治理与 Go 模块名迁移

## 变更概要

分两批原子提交落地 P0 与 P1 治理项：

1. **Batch 1 (`46ac27e7`) — CI 闭环与仓库卫生治理**：
   - **PR 门禁补全**：
     - 新增 `.github/workflows/test-openflare-server.yml`，覆盖 Go 架构守卫、SPDX 许可证校验、代码生成一致性检查（`generate-attack-rule-ids.mjs --check`、`generate-automation-catalog -check`）、PR 增量 `golangci-lint`（`--new-from-rev` 避免被历史存量阻塞）、`go test -race -count=1 ./...`，以及前端 PoW 资源检查、Biome 格式、`tsc --noEmit` 与 Vitest。
     - 新增 `.github/workflows/test-openflare-tunnel.yml`，在 `amd64`/`arm64` 双架构上校验安装/更新脚本语法、运行 `cargo test --locked`（含 `e2e_tunnel`），并校验 `openflare-relay` / `openflared` `--version`。
     - 修正 `.github/workflows/codeql.yml` 与 `.github/workflows/eslint.yml` 的过期 `dev` 分支监听为 `canary`。
   - **Tunnel 镜像发布与 Canary 通道对齐**：
     - 参照 `edge`/`dns` 架构新增 `.github/actions/tunnel-build-info/action.yml`，在 `build-release-openflare-tunnel.yml` 补充 `Dockerfile.{relay,flared}` diff 监听与 `tunnel-build-info` 产物输出。
     - 将 `build-image-openflare-relay.yml` 与 `build-image-openflared.yml` 接入 `workflow_run`（保留 `workflow_dispatch`）及 `sparse-checkout`，在 `canary` 推送与 tag 发布时自动产出 `:canary` / `:latest` / `:beta` 多架构镜像与 provenance attestation。
   - **构建与忽略规则清理**：
     - 更新 `Makefile`：`build-edge` 安装产物至 `bin/openflare-edge`，新增 `test-edge`、`test-compute`、`test-components`，`format` 排除 `./ref/` 与 `components/edge/vendor/`，统一支持 `CARGO_TARGET_DIR`。
     - 修复 `tools/lint/update_go_license.sh` 未剪枝 `./ref`、`components/*/target` 与 `components/edge/vendor` 的问题；清理 `tools/codegen/swagger.sh` 失效 `--exclude` 参数。
     - 精简 `.gitignore`（移除无关 Python/Django/Flask/Jupyter 等 200 余行模板规则与失效路径，显式保留 `# rust target/` 与精简 Python 忽略）和 `.dockerignore`（移除 `anubis-source` / `s3_cache/` / `internal/router/dist/`，补充 `.agents` 与 `ref`）。
   - **共享 crate 与前端说明对齐**：
     - 删除 `components/shared/{compute-call,rathole-client}/Cargo.lock` 与 `components/shared/probe/.gitignore`，新增统一的 `components/shared/.gitignore`（忽略 `target/` 与 `Cargo.lock`），由下游二进制工作区统一锁版本。
     - 更新 `frontend/README.md` 与 `frontend/README_zh.md` 去除残余 Wavelet 脚手架文案（保留 Next.js 生成的 `frontend/AGENTS.md`）。

2. **Batch 2 — Go 模块名纯机械迁移（`github.com/Rain-kl/Wavelet` → `github.com/Rain-kl/OpenFlare`）**：
   - 更新 `go.mod`、全仓非历史 `.go` 源文件、`docker/Dockerfile{,.backend,.cross}`、`.github/workflows/build-release.yml` `-ldflags`、`.github/ISSUE_TEMPLATE/{bug_report,feature_request}.yml`、活跃 `.agents/skills/` 以及 `docs/{,en/}design/index.md`（保留历史 dated `.agents/notes/` 与数据库迁移 SQL 中的 Wavelet 历史词条）。
   - 使用 `make swagger` 重新生成 `api/swagger/{docs.go,swagger.json,swagger.yaml}` 并校验 `internal/automationcontract/catalog.json` 零漂移。

## 验证记录

- Go：`go build ./...`、`tools/lint/update_go_license.sh --check`、`go run ./tools/codegen/generate-automation-catalog -check`、`node tools/codegen/generate-attack-rule-ids.mjs --check`、`golangci-lint run --new-from-rev=HEAD`（0 issues）、`go test -race -count=1 ./...`（全部 97 个 Go 包通过）。
- Rust：`make test-components`（`components/edge` 65/65、`components/compute` 2/2、`components/tunnel` 18/18、`components/dns` 8/8）及共享库单测（`probe`、`compute-call --all-features`、`rathole-client`）均通过。
- 前端：`node scripts/generate-pow-assets.mjs --check`、`pnpm check:i18n`（6487 keys, 3 locales）、`pnpm format:check`、`pnpm exec tsc --noEmit --jsx preserve`、`npx eslint . --max-warnings 0`、`pnpm vitest run`（85 files, 410 tests）全部通过。
- 配置与构建脚本：`make -n build-all package-compute` 与所有 `.github/workflows/*.yml`、`.github/actions/*/action.yml`、`docker-compose.yaml` YAML 解析均通过。
