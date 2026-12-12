# Agent Note: 主控静态构建选择纯 Go SQLite 驱动

Status: implemented

## Problem

镜像和发布工作流关闭 CGO 编译主控。嵌入的 CrowdSec 默认引用依赖 CGO 的 SQLite 驱动，导致构建无法解析 `sqlite3.Error` 和 `sqlite3.ErrBusy`。

## Decision

镜像和发布工作流使用 `embed_frontend,sqlite_modernc`，与现有 Makefile 和 Docker 交叉构建一致。CrowdSec 由此选择纯 Go SQLite 驱动，交叉编译继续使用 `CGO_ENABLED=0`。

## Alternatives considered

- 启用 CGO 可以沿用 CrowdSec 的默认驱动。跨平台发布需要为每个目标维护 C 工具链，也改变了当前静态构建方式。
- 通过全局 `GOFLAGS` 统一添加标签可以减少重复配置，但会把服务端的驱动选择扩展到同一工作流里的 CLI 等其他 Go 构建步骤。

## Consequences

主控静态编译沿用仓库现有的纯 Go 驱动选择。新增静态构建入口需要同步指定该标签。

## Verification

在 `CGO_ENABLED=0` 下比较有无 `sqlite_modernc` 时的 CrowdSec SQLite 编译结果，并编译主控入口。
