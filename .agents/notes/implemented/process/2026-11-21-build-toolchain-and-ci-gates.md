# Agent Note: 构建工具链与 CI 门禁

Status: implemented

## Problem

两件互不相关但同类的问题：Docker 构建用的 Go 版本与 `go.mod` 声明的版本不一致导致 Canary 镜像在 `go mod download` 阶段失败；仓库缺少 PR 门禁，格式、许可证头、代码生成一致性与架构守卫只能靠人工检查。

前者根因是官方 Golang 镜像设置了 `GOTOOLCHAIN=local`，而 `go.mod` 要求更新版本；后者根因是只有 Edge 一条构建流水线，Go 与前端没有任何强制检查。

## Decision

### Go 工具链单一来源

Server 完整镜像、独立后端、跨平台构建、Relay 与 Flared 共用根目录 `go.mod`。它们用官方 Golang 镜像启动 Go，并在安装依赖前通过 `docker/go-toolchain.sh` 把 `go.mod` 的版本写入用户级 Go 配置；**外层 `GOTOOLCHAIN` 留空**，避免官方镜像的默认值覆盖所选版本。

GitHub Actions、Docker Compose 与 `make cross-build` 走同一个 Dockerfile 内的工具链选择步骤。**对 Go 版本的更新只改 `go.mod`**，跨平台 Dockerfile 仍保留 Alpine 版本参数。

### PR 门禁

新增 `test-openflare-server.yml`：Go 架构守卫、SPDX 许可证校验、代码生成一致性（`generate-attack-rule-ids.mjs --check`、`generate-automation-catalog -check`）、PR 增量 `golangci-lint`（`--new-from-rev` 避免被历史存量阻塞）、`go test -race -count=1 ./...`，以及前端 PoW 资源检查、Biome 格式、`tsc --noEmit` 与 Vitest。

新增 `test-openflare-tunnel.yml`：`amd64` / `arm64` 双架构校验安装/更新脚本语法、`cargo test --locked`（含 `e2e_tunnel`）、校验 `openflare-relay` / `openflared` `--version`。

修正 `codeql.yml` 与 `eslint.yml` 的过期 `dev` 分支监听为 `canary`。

### 镜像与 Canary 通道对齐

参照 `edge` / `dns` 架构新增 `.github/actions/tunnel-build-info/action.yml`，在 Tunnel 发布工作流补 `Dockerfile.{relay,flared}` diff 监听与 `tunnel-build-info` 产物输出。`build-image-openflare-relay.yml` 与 `build-image-openflared.yml` 接入 `workflow_run`（保留 `workflow_dispatch`）与 `sparse-checkout`，在 `canary` 推送与 tag 发布时自动产出 `:canary` / `:latest` / `:beta` 多架构镜像与 provenance attestation。

### 仓库卫生

`Makefile` 的 `build-edge` 安装产物到 `bin/openflare-edge`，新增 `test-edge` / `test-compute` / `test-components`；`format` 排除 `./ref/` 与 `components/edge/vendor/`，统一支持 `CARGO_TARGET_DIR`。

修复 `tools/lint/update_go_license.sh` 未剪枝 `./ref`、`components/*/target` 与 `components/edge/vendor` 的问题；清理 `tools/codegen/swagger.sh` 的失效 `--exclude`。

`.gitignore` 移除无关的 Python/Django/Flask/Jupyter 等 200 余行模板规则与失效路径，显式保留 `# rust target/` 与精简 Python 忽略；`.dockerignore` 移除 `anubis-source` / `s3_cache/` / `internal/router/dist/`，补充 `.agents` 与 `ref`。

删除 `components/shared/{compute-call,rathole-client}/Cargo.lock` 与 `components/shared/probe/.gitignore`，新增统一的 `components/shared/.gitignore`（忽略 `target/` 与 `Cargo.lock`），由下游二进制工作区统一锁版本。

`make check-rust-locks` 在本地读取各组件的 `Cargo.lock`，比较同一注册表、同名、同一主次版本的稳定补丁。它也是 `make test-components` 的前置检查。单个组件的 `cargo test --locked` 只能保证当前锁文件可用，发现不了其他组件漏升。检查保留[独立发布目录](../architecture/2026-11-25-repository-layout.md)，不合并工作区、不自动改版本。不同主次版本、预发行、`0.0.x`、Git 和路径依赖不参与比较。

### 模块名迁移

`github.com/Rain-kl/Wavelet` → `github.com/Rain-kl/OpenFlare`：更新 `go.mod`、全仓非历史 `.go` 源文件、`docker/Dockerfile{,.backend,.cross}`、发布工作流 `-ldflags`、Issue 模板、活跃 `.agents/skills/` 与 `docs/{,en/}design/index.md`。**保留历史 dated notes 与数据库迁移 SQL 中的 Wavelet 历史词条**。重新生成 `api/swagger/{docs.go,swagger.json,swagger.yaml}` 并校验 `internal/automationcontract/catalog.json` 零漂移。

## Alternatives considered

**在 Dockerfile 里硬编码 Go 版本**。会让版本出现在两处，`go.mod` 升级时必然漏改一处；从 `go.mod` 读取并写入用户级 Go 配置，让版本只有一个来源。

**PR 门禁直接跑全量 `golangci-lint`**。会立刻被历史存量阻塞，导致门禁长期红着并被绕过；`--new-from-rev` 只检查增量，让门禁先立起来，存量另行清理。

**保留 `.gitignore` 的上游模板规则**。无害但会让"这个文件为什么被忽略"无法回答；显式只保留本项目需要的规则。

**模块名迁移与新功能同批提交**。会让 diff 无法审阅；纯机械迁移单独一批，只改导入路径与生成物。

## Consequences

收益：Go 版本只有 `go.mod` 一个来源；PR 有可执行的 Go/前端/Tunnel 门禁；仓库卫生规则可读；模块名与项目名一致。

代价：本地锁文件检查需要 Python 3.11+。同一版本线存在上游精确锁定时，检查仍列出差异，需按[依赖更新说明](../../../../CONTRIBUTING.md#依赖更新)核对。

`go-toolchain.sh` 成为所有 Docker 构建的前置步骤，任何镜像调整都要确保它被执行；`--new-from-rev` 意味着存量问题会长期存在，只有新增代码被约束。

验证：`go build ./...`、`tools/lint/update_go_license.sh --check`、`go run ./tools/codegen/generate-automation-catalog -check`、`node tools/codegen/generate-attack-rule-ids.mjs --check`、`golangci-lint run --new-from-rev=HEAD`（0 issues）、`go test -race -count=1 ./...`（97 个 Go 包）、`make test-components`、前端 `check:i18n`（6,487 keys / 3 locales）+ `format:check` + `tsc` + `eslint` + Vitest（85 文件 / 410 用例）、所有 workflow/action/compose YAML 解析通过。
