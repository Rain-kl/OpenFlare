# Agent Note: Edge 协议补丁的独立构建与退出条件

Status: implemented

## Problem

[HTTP/3 原生接入](2026-12-07-http3-ingress.md)共用 Pingora 代理。部分协议状态发生在 Edge 收到请求之前，无法仅在代理层修复。直接提交四个依赖的源码会使后续版本升级难以审查。

## Decision

默认 Cargo 和 Docker 构建继续使用发布版。仅在显式选择补丁构建时，由 `components/edge/patches/prepare.py` 读取版本清单，核对原锁文件的 SHA-256，在临时同级目录应用差异，并只改写副本的路径依赖与锁文件来源。Docker 构建参数为 `EDGE_PROTOCOL_PATCHES=1`。CI 在 Linux amd64 上运行完整验证，并在原生 Linux ARM64 上验证补丁的锁定构建、Edge 单元测试与本机 HTTP/3。ARM64 不运行仅发布 x86_64 Linux 二进制的 h3spec，也不运行额外的 amd64 专用套件。

## Alternatives considered

不维护长期分叉，不将完整第三方源码提交到仓库。保留 [HTTP/2 流控](../bug-fix/2026-12-15-h2-flow-control-isolation.md)与 [HTTP/3 上传](../bug-fix/2026-12-15-h3-open-upload-streaming.md) 的默认路径，避免要求全部用户切换到修改过的 TLS 和协议栈。

## Consequences

补丁覆盖 h3、h3-quinn、pingora-core 与 rustls 的指定版本。升级后必须逐项复核，版本或校验和不匹配即停止。上游通过对应回归后删除补丁，将仍需保留的适配与回归迁回默认路径。h3 的测试依赖相邻的 h3-quinn 源码，移除任意一项时须同时调整测试。未声明长度的 H3 上传仍有 8 MiB 上限。H2 请求体空闲期限在选定源站后使用该请求的响应头超时，避免站点或条件规则将源站超时设得更短时优先返回 502。

## Verification

Linux x86_64 本地验证包含 Edge 单元测试、h3 单元与文档测试、H2 连接复用和读写超时、h3spec、独立 HTTP/3 与 QUIC/TLS 向量。0-RTT 保持关闭。校验和错误的测试归档在解包前被拒绝。复现与退出步骤见 `components/edge/patches/README.md`。本地结果不覆盖 Docker 或 ARM64。

## 参与模型及分工

GPT-6：对照历史补丁和当前发布版，完成移植、构建隔离、协议回归与文档整理。

GPT-6.2 Astra：以当前主线为基线，保留已经合并的 HTTP/2 和 HTTP/3 行为，更新可选适配差异并补充原生 ARM64 验证。
