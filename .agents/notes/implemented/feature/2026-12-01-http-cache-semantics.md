# Agent Note: 反向代理 HTTP 缓存语义与分布式失效

Status: implemented

## Problem

把 Pingora 的 HTTP 缓存接到 OFC 块池之后，缓存语义暴露出三类缺陷：

**新鲜度算错**。Pingora 完成响应准入后，`Age` / `Date` 与请求耗时没有被用来修正过期时间，`Expires` 直接用响应时刻计算，OFC 又按修正后的时间再扣一次年龄。表现为"刚写入就过期"或"过期了还在命中"。

**失效不跨节点**。写请求只在命中的那个节点失效本机变体，同组其他节点的旧副本继续命中；`304` 显式修改 `Vary` 后仍返回旧声明；`only-if-cached` 未命中时照常回源。

**分布式缓存边界不清**。最初让 HTTP 响应参与跨节点共享，但源站决定新鲜度，Edge 无法证明站外写入与网络分区期间的全局写入次序，跨节点共享会把"某节点读到的旧响应"变成"全网读到的旧响应"。

## Decision

### 只共享可证明的内容

Pages 内容块可由签发的 OFPD 描述与块摘要确认，适合区域缓存。可缓存的 HTTP 响应留在本机：成功写请求清除本机变体并撤销早先的填充，跨节点失效用有界、去重的通知广播。主控停止发送 `ofc-http.v1`，旧 Edge 收到缺项后撤下共享目录；已保存的 `http_groups` 字段可读但忽略。

共享缓存的连续性用"活跃同组会话 + 已确认图谱的会话集合"标记；链路变化后清除共享命名空间，站点本地缓存保留。新客户端只接收带会话标记的响应，旧客户端仍能解析新服务端的旧帧格式。

### 新鲜度

Pingora 完成响应准入后，Edge 用上游 `Age`、`Date` 与请求到响应耗时修正 Age 基准与过期时间；相对有效期从该基准起算，`Expires` 用 `Date` 计算有效期；OFC 直接使用修正后的时间，不重复扣除年龄。`304` 复用 Pingora 的合并与条件验证流程，单独替换这次响应的 `Age` 与 `Date`。`no-cache` 禁止两种陈旧响应路径；后台重验证接 Pingora 的陈旧响应回调并继续遵守响应元数据窗口。

状态白名单：200/203/204/30x/404/405/410/414/501。`max-age=0` / `s-maxage=0` 禁用默认 60 秒 SWR/SIE；`Proxy-Authorization` 旁路；`Cookie` 禁用启发式 `static_ttl`；自定义覆盖头纳入 `Vary`；`304` 返回 `Set-Cookie` / `private` / `no-store` / `Vary: *` 时立即驱逐旧缓存并透传 `Set-Cookie`。SWR 后台子请求跳过 WAF / PoW / 限流与重复访问日志。`only-if-cached` 在代理尝试回源之前终止，既有本机或邻居命中继续可用。

### 缓存键

主缓存键用站点配置摘要；路由缓存配置随路由一起散列；Compute 在此基础上保留独立部署代次；邻居共享继续验证站点摘要与组代次。键用原始目标字节构建，`path_exact` / `path_prefix` 拒绝 `..` 与 `%2e%2e`；`Range` 开放到命中路径，按请求起始偏移预取对应 64 KiB OFC 块，严格禁止对非 200 / 无 `Content-Range` / 已编码响应触发下游 Gzip；HTTP 索引容量随 OFC 配额在 4–64 MiB 自适应。

### 分布式读与失效

`openflare_mesh::RpcRouter` 在 `ChannelKind::CacheRpc` 上多路复用 `http-cache.v1` 与 `ofc.v1`。一跳分布式读目标 <20 ms；写失效用异步广播，元数据用相对 `remaining_ttl_ms` / `age_ms` 重建以免疫时钟偏移，保留 `Vary`，校验 `Content-Length`，严格排除 `Cookie` / `Authorization` / `Proxy-Authorization` / `Set-Cookie` / `private` / `no-store`。

远端只公布完整、显式公开、仍新鲜的响应；响应保留 `Age` 与期限，按 `Vary` 校验请求；响应头、正文与并发都有硬上限，远端读取超时 50 ms 内回到本机流程；远端命中不重新发布。

本机响应头发送前读取首块，20 ms 内读不到就按未命中处理；已通过校验的首块直接用于本次响应，后续正文按已有块流读取。`WireHttpMeta` 用紧凑二进制编解码与零拷贝 `Bytes` 切片；`serve_peer_get` 单次分配拼装载荷并使用独立信号量；内存块免占 `hits` 信号量；`select_http_peers` 只对 primary 做 HRW 并纳入 `self_id`（owner 只探测 1 个次选，非 owner 取 HRW top-2），次级槽位 Miss 时回查主槽位匹配 `meta.variance()`。

### 韧性与资源

OFC 磁盘 `flock` 支持 120 秒后台重连；OFPD 预签名不可达 30 秒退避；发布预检免受并发限流；`sites.v1` 异常时允许续租目录。`cache_lock_wait_timeout` 校验 1..=60，`cache_max_lock_retries` ≤ 16。`Cache::stage` 在磁盘写入失败/超时/未挂载时回退内存层；`admit_remote_hit` 本地落盘失败时保留瞬态 `Hit`，不丢弃已下载响应。

## Alternatives considered

**让 HTTP 响应也参与跨节点共享**。能显著提高命中率，但 Edge 无法证明站外写入次序，跨节点共享会把局部陈旧放大成全局陈旧；因此只在"源站显式声明公开且仍新鲜"的响应上做一跳读取，写失效用通知而不是共享状态。

**失效靠 TTL 自然过期，不做写后广播**。实现简单，但写请求之后的一整个 TTL 窗口内同组节点都会返回旧内容；广播的代价是有界的（去重、限制在已授权组与在线节点）。

**把 `max_object_bytes` 留在 HTTP 缓存键里**。键里带节点本地限制会导致同一对象在不同节点有不同键，无法跨节点命中；改为在准入/查找时用 `LookupPolicy` 施加每节点限制。

**保留 Pages 冷代填的 `METHOD_FILL` 与 60/80 ms 超时**。会在超时后触发 2 倍回源放大；统一改用 `METHOD_BATCH_READ` + `join_origin`（25 ms 加入在途回源）后回源次数收敛。

## Consequences

收益：24 小时看板首屏未压缩响应体从 83,990 字节降到 6,233 字节（含 SSE 帧开销）；陈旧响应、`Vary` 变更、`only-if-cached` 三类语义缺陷都有端到端回归；`Range` 命中不再回源。

代价：语义分支极多（状态白名单、SWR 边界、`Vary` 驱逐、`only-if-cached`），任何新增状态码或头都需要同步判断是否进缓存；分布式读与失效是两套独立路径，调试时要先确定走的是哪条。

已知边界：HTTP 缓存的失效广播存在按写入、按邻居放大的任务扇出，gRPC 并发限制只在发送侧，前置任务队列没有统一预算；批量写入叠加慢邻居时的排队量、失效时效与回源次数仍需实测再设计有界合并调度。
