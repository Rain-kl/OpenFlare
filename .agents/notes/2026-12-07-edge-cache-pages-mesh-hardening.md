# 2026-12-07 Edge HTTP 缓存、Pages/OFPD 与 Mesh 传输加固（M4–M6）

## Summary
- **Milestone 4 (`c7abd7f2`)**：
  - 分离 `openflare-ofc` `Disk::pin` / `pin_all` 锁争用与缺块状态，在 `Hit::seek` 时及时释放无关块 pin；改 `Memory::admit` 为带 1/8 弹性余量（上限 16 MiB）并在淘汰/竞争路径同步调用 `crossbeam_epoch::pin().flush()` 清理延迟节点与检查 TinyLFU 返回值，杜绝 `Memory` 假索引与信号量死锁。
  - 将 `Disk` 的 `statvfs`、建段/删段与 `write_all_at` 移出 `store` 锁并追踪 `inflight_writes`，解决 RAM/Disk 并发写入 TOCTOU。
  - 以无锁每资源原子代际计数（`active_fences` + `ResourceStamp`）取代固定 4096 条目 LRU 写入围栏；隔离 OFPD 节点 `origin_fill` 许可与 8s 回源超时；清理失败元数据 Singleflight 挂载，并设 30s 慢客户端回填阈值。
- **Milestone 5 (`9d791564`)**：
  - HTTP 缓存语义补齐：200/203/204/30x/404/405/410/414/501 状态白名单、`max-age=0`/`s-maxage=0` 禁用默认 60s SWR/SIE、`Proxy-Authorization` 旁路、`Cookie` 禁用启发式 `static_ttl`、自定义覆盖头纳入 `Vary`、`304` 返回 `Set-Cookie`/`private`/`no-store`/`Vary: *` 立即驱逐旧缓存并透传 `Set-Cookie`；Pingora SWR 后台子请求跳过 WAF/PoW/限流与重复访问日志。
  - 韧性与安全：OFC 磁盘 `flock` 支持 120s 后台重连；OFPD 预签名不可达 30s 退避、发布预检免受并发限流、允许 `sites.v1` 异常时续租目录；Legacy Pages 归档限制扫描数/累计字节并拦截 7z 重解析点/非常规 POSIX 文件；`compute` `ACCEPTED` 写入受超时保护；控制面 `getOrBuildMeshSnapshot` 引入 `singleflight` 与预序列化 LSDB。
- **Milestone 6**：
  - **反向代理缓存 `Range` 与索引优化**：开放 `Range` 入缓存命中路径（Pingora `range_header_filter` + `Hit::seek`）并按请求起始偏移预取对应 `64 KiB` OFC 块，严格禁止对非 `200`/`Content-Range`/`Content-Encoding` 响应触发下游 Gzip；`BlockRef::read` 优先命中 RAM 层、`Cache::stage` 对 `>= 16 KiB` 块卸载 SHA-256 至 `spawn_blocking`；HTTP 索引容量随 OFC 配额在 `4–64 MiB` 自适应调整；采用原始目标字节构建键与资源 ID、`path_exact`/`path_prefix` 拒绝 `..`/`%2e%2e`、实现 RFC 9111 §4.4 同源 `Location`/`Content-Location` 写失效；配置摘要纳入 `&config.cache` 且校验 `cache_lock_wait_timeout`（`1..=60`）与 `cache_max_lock_retries`（`<= 16`）。
  - **Pages 静态预压缩与 RFC 9110**：Legacy 与 OFPD 统一支持 `.br`/`.gz` 同名预压缩文件按 RFC 9110 `Accept-Encoding` q 权重协商返回（`Range` 与已压缩二进制扩展名旁路，带 `Vary: Accept-Encoding` 与 `-br`/`-gz` ETag 后缀）；早期 `405 Allow: GET, HEAD`、`HEAD` 忽略 `Range`、Basic Auth 下发 `Cache-Control: private, no-store`、`pages_resolve` 先检查 `entry_file` 再 SPA 回退并规整 `.`、修复 `api_proxy_path = "/"`、Legacy `NotADirectory` 转 404、`serve_ofpd` 块超时及速率限制统一下沉；OFPD Zstd 解码复用线程局部解码器并在 `fill_origin` 中使用 `spawn_blocking`；控制面/Edge 通过 `ttl_sec` 与 `tokio::time::Instant` 摆脱墙钟漂移，并清理 superseded Legacy hash 目录。
  - **Mesh 证书轮换与传输细节**：`NodeIdentity` 满 300 天触发 `Mesh::rotate_identity()` 并平滑重建 gRPC/QUIC TLS；隧道本地转发启用 `TCP_NODELAY`、延迟签名路由信封，以及 `control/mod.rs` 对性能策略/隧道下发使用 `read_bounded`。
