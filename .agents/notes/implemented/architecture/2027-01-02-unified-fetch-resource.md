# Agent Note: 统一外部资源下载器 `tools/fetch-resource`

Status: implemented

## Problem

外部静态数据集（GeoLite2 / sapics MMDB、bgp.tools 路由与标签表、可选 CAIDA 关系数据）的下载逻辑原先分散在四处各自维护的独立实现中：`scripts/fetch-netintel-dbs.sh`、`scripts/fetch-agent-geoip-mmdb.sh`、`internal/apps/openflare/netintel/sync.go` 以及 `pkg/geoip/mmdb.go`。CI 构建镜像、主机安装脚本与主控在线同步各自重复实现 HTTP 重定向 UA 保留、重试、校验、原子写盘与 `manifest.json` 序列化，上游仓库地址或资产布局变化需要同时修改多处脚本、YAML 和 Go 代码。

## Decision

将所有外部资源下载核心逻辑收敛到 `tools/fetch-resource`（零第三方依赖、纯 Go 标准库）：

- **可复用库 `package fetchresource`**（`tools/fetch-resource/fetcher.go`）：对外暴露 `DownloadFile`、`DownloadBytes`、`FetchChecksums`、`FetchAssets`、`NewHTTPClient`、`PresetAssets`、`IsFreshFile`、`VerifyGzipFile`、`VerifyBzip2File`、`VerifyMMDBFile`、`LoadManifest` 与 `WriteManifestAtomic`；默认源统一指向 `https://github.com/Rain-kl/OpenFlare-Data/releases/download/latest`。库层不依赖 `asynq`，HTTP 403 由 `HTTPStatusError.IsForbidden()` / `IsHTTPForbiddenError()` 暴露，交由调用方映射重试策略。
- **独立多平台 CLI**（`tools/fetch-resource/cmd/fetch-resource/main.go`）：提供 `--preset`（`dns-geoip` / `edge-geoip` / `sapics` / `bgptools` / `netintel` / `netintel-sapics` / `all`）、`--geoip-source`、`--write-manifest`、`--keep-existing`、`--verify-mmdb`、`--url-override` 等参数，并兼容 `NETINTEL_*` / `GEOIP_*` 环境变量。
- **单一 Shell 入口**（`scripts/fetch-openflare-data.sh`）：仅负责定位预编译 `fetch-resource` 二进制（`FETCH_RESOURCE_BIN`、脚本同级、`ROOT/fetch-resource`、`ROOT/bin/fetch-resource`）或在源码仓库内临时 `go build` 后按调用者原工作目录执行，彻底删除 `scripts/fetch-netintel-dbs.sh` 与 `scripts/fetch-agent-geoip-mmdb.sh`。
- **主控复用**：`internal/apps/openflare/netintel/sync.go`、`pkg/geoip/mmdb.go`（通过 `DownloadRequest.Client` 保留 `httppool.NewClient` 连接池）与 `pkg/netintel/bgptools.go` 全部直接引入 `github.com/Rain-kl/OpenFlare/tools/fetch-resource`。
- **发行包与镜像构建**：`publish-release-openflare-{dns,edge}.yml` 在打包阶段交叉编译静态 `fetch-resource` 并随 `scripts/fetch-openflare-data.sh` 一同写入 tar.gz，确保目标主机无需安装 Go 工具链；`docker/Dockerfile` 与 `docker/Dockerfile.dns` 均构建并调用同一 `fetch-resource` 二进制。

## Alternatives considered

- **继续保留 Shell 脚本实现并用 `curl` 合并**：在多平台构建（含 Windows/macOS 开发与无 `bash`/`curl`/`sha256sum` 差异环境）中难以统一行为，且主控 Go 代码仍需维护另一套下载器，无法消除双轨实现。
- **给 `tools/fetch-resource` 单独建 `go.mod` 子模块**：虽然便于独立发布，但会导致主控导入时引入 `go.work` 或本地 `replace` 指令；因为该包只依赖 Go 标准库，直接归属根模块 `github.com/Rain-kl/OpenFlare` 既可被主控零配置引入，也可被 `go build` 独立交叉编译，维护成本最低。

## Consequences

- **收益**：下载源 URL、重定向 UA 保留、403/429 不重试、SHA-256 / gzip / bzip2 / MMDB 校验、原子替换和 `manifest.json` 格式只有单一实现；`netintel/sync.go` 与 `pkg/geoip/mmdb.go` 净减少近两百行重复代码；`openflare-dns` / `openflare-edge` 发布包在无 Go 环境下直接运行静态 `fetch-resource`。
- **代价**：各 CI 稀疏检出需多包含 `go.mod`、`go.sum`、`tools/fetch-resource` 并执行 `actions/setup-go`；`scripts/fetch-agent-geoip-mmdb.sh` 旧路径已退役，直接引用该 raw GitHub URL 的外部旧文档需改为 `scripts/fetch-openflare-data.sh`（相关约束已在 [仓库布局与组件目录收口](2026-11-25-repository-layout.md) 同步更新）。
