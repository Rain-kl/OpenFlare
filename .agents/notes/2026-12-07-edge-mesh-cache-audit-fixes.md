# 2026-12-07 Edge / OFC / Mesh 全链路评审问题落地与架构对齐

## 背景与边界裁定
对照代码逐条核查针对请求入站、反向代理缓存、Pages OFPD、`openflare-ofc` 与 `openflare-mesh` 的系统评审，执行以下精准取舍：

### 已落地修复与对齐
1. **Mesh 安全吊销与容错（Commit 1）**：
   - `GrpcTransport` 为每条入站 `AuthorizedTlsStream` 绑定基于 `oneshot` + `revoked` 幂等标志的主动断流通道并在 `InboundConnCleanup::drop` 回收；`InvokeService` 与 `PingService` 入口实时核验 `server_active` 与 `PeerDirectory` 的 `cert_sha256`；`sync_peers` / `revoke` 同步驱逐被移除或换证连接；`accept_task` 遇到瞬时错误记录日志并 `50ms` 退避重试。
   - `QuicTransport::sync_peers` 区分成员移出（立即关闭）与本地证书轮换（保持 `drain_timeout` 平滑排空）。
   - `H2_STREAM_WINDOW` 调至 `2 MiB`。
2. **`openflare-ofc` 与 Pages 区域读（Commit 2）**：
   - 修复 `Disk::try_reuse_slot` 多余的 `self.probation.len() >= self.probation_limit` 条件，恢复 SLRU 100% 满容写入后才按 `protected_limit = 80%` 淘汰试用区。
   - `Cache::stage` 在磁盘写入失败/超时/未挂载时回退 `self.memory`。
   - `RegionalCache::fetch` 改为 `resolved[..required_count].iter().all(|&done| done)`，避免预读块命中提前截断必需块查询；同步退役无条件 Pages 冷代填 `METHOD_FILL` 与 `peer_fill.rs`，统一采用 `METHOD_BATCH_READ` + `join_origin`（25ms 加入在途回源），根治 60ms/80ms 超时触发 2x 回源放大。
3. **Edge HTTP 缓存、Pages、观测性与大集群拓扑（Commit 3）**：
   - **分布式 HTTP 缓存**：`WireHttpMeta` 改紧凑二进制编解码并零拷贝 `Bytes` 切片；`serve_peer_get` 单次分配拼装载荷并使用独立 `peer_gets(24)` 信号量；`lookup_local` 与 `Hit::read_body` 对内存块（`BlockRef::is_memory()`）免占 `hits` 信号量；`select_http_peers` 仅对 `primary` 做 HRW 且纳入 `self_id`（owner 仅探测 1 个次选，非 owner 取 HRW top-2），`serve_peer_get` 在次级槽位 Miss 时回查主槽位匹配 `meta.variance()`；`notify_write` 移除 `20ms` RTT 过滤（超时延至 `250ms`）；`admit_remote_hit` 本地落盘失败时保留瞬态 `Hit` 不丢弃已下载响应。
   - **Pages & 可观测性**：`serve_pages` 在 `405` 与 `301` 目录跳转透传 `pow_cookie`；新增 `HIT_MESH`、`PAGES_HIT`、`PAGES_MESH`、`PAGES_MISS` 上报并在前端 `resolveCacheOutcome` 同步支持。
   - **控制面 >25 节点拓扑发现**：`selectMeshNeighborsAt` 保留 2 个槽位实施每 2 分钟对称时间片轮转探测弦，使 >25 节点集群可动态发现同城非相邻 ID 节点。
   - **文档对齐**：刷新 `edge-cache-design.md`、`edge-artifact-cache-framework.md`、`observability-data-model.md`、`performance-policies.md` 与 `changelog/index.md`。

### 刻意未采用 / 纠正的评审项
- **保留 `GrpcTransport::is_connected` 语义**：`RoutingTable` 已通过 `QualityTracker::evaluate_link` 过滤无有效 RTT 样本节点，且 `probe_task` 依赖 `is_connected` 发起首次探测；改为检查 `warmed` 会导致 gRPC 探测死锁。
- **保留 `proxy -> control` 启动依赖与 `ofc_memory_capacity_mib = 0` 默认值**：`--upgrade` 优雅重载期间旧进程在排空前持有 `owner.lock`，提前阻塞等待盘锁会破坏热升级；默认关闭 L1 内存则是为 `512 MiB` 低配节点保留 OS Page Cache 预算。
- **保留 `CacheRpc` 单跳 gRPC 与 HTTP/Pages 上层协议分离、保留 gRPC 双端连接**：HTTP/2 Client/Server 非对称模型要求双方各自拨号；HTTP 无预知块清单不宜强行并轨为 2-RTT；`ComputeRelay`/`TunnelRelay` 与 `CacheRpc` 的协议分离符合吞吐/抗丢包/低延迟权衡。

## 验证结果
- `RUSTFLAGS="-D warnings" cargo test --manifest-path components/shared/mesh/Cargo.toml`：10 passed; 0 failed; 0 ignored
- `RUSTFLAGS="-D warnings" cargo test --manifest-path components/shared/ofc/Cargo.toml`：14 passed; 0 failed; 0 ignored
- `RUSTFLAGS="-D warnings" cargo test --manifest-path components/edge/Cargo.toml`：92 passed; 0 failed; 0 ignored
- `go test -count=1 ./internal/apps/openflare/agent/...`：passed
- `cd frontend && ./node_modules/.bin/tsc --noEmit && ./node_modules/.bin/vitest run tests/openflare/access-log-utils.test.ts`：3 passed; 0 failed
