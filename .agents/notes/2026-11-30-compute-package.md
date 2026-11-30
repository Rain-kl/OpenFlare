# 独立 Compute 发布归档

`make package-compute VERSION=…` 使用现有 release 构建目标，在 amd64 或 arm64 Linux 生成单独的 Compute 归档。归档含剥离符号的二进制、版本文件、许可证及 SHA-256 校验清单。沿用仓库现有发布包布局，现有 Edge 构建无需引入 Wasmtime。
