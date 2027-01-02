# 边缘缓存策略设计

OpenFlare Edge（`components/edge/src/proxy/cache.rs` 与 `components/edge/src/proxy/cache/ofc.rs`）基于共享 `openflare-ofc` 引擎实现 TinyUFO 内存热缓存及分段 LRU 磁盘存储，结合节点性能策略开关与站点规则（Proxy Route）策略实现可控的本机与 `<20ms` 分布式 HTTP 响应缓存。访问日志中的 `cache_status` 字段定义见 [OpenFlare Edge 上报协议与观测数据模型](./observability-data-model.md#25-access_logsl1-业务明细与被动链路观测)。

---

## 1. 双层开关与缓存作用域

进入边缘缓存链路须同时满足以下控制条件：

1. **节点性能策略（`cache_enabled`）**：控制 `EdgeCache` 存储是否启用于当前节点；关闭时整台节点跳过缓存查写。
2. **站点路由开关（`route.cache_enabled`）**：控制该反向代理路由是否参与缓存；关闭时直接回源。
3. **功能互斥边界**：未选择 `edge_protected` 共享范围时，启用站点认证（`site_auth_ttl_hours != 0`）或 HTTP Basic Auth 的站点跳过响应缓存；选择 `edge_protected` 时，鉴权仍在缓存查读前完成（覆盖本机、邻居和 Range），通过后仍要求源站声明 public 或 s-maxage 并提供有效期。受保护请求携带业务 Cookie 时跳过本机和邻居缓存，仅含站点认证 Cookie 时可共享。禁止复用陈旧响应。Pages 静态资源直接由 `components/edge/src/pages/` 凭 `ETag`/`Range` 本地服务，不经过代理缓存层。

---

## 2. 两阶段缓存判定（`components/edge/src/proxy/cache.rs`）

### 2.1 请求侧准入（Stage A）

收到请求后，`EdgeCache::enable` 执行以下准入检查，任一条件不满足则跳过缓存查写（最终记录为 `BYPASS` 或 `-`）：

* **方法限制**：仅缓存 `GET` 请求；`HEAD`、`POST` 等非 `GET` 方法直接旁路。
* **敏感/升级请求头旁路与 `Range` 分片命中**：携带 `Authorization`、`Proxy-Authorization` 或 `Upgrade`（如 WebSocket）请求头的请求直接跳过缓存；携带 `Range` 的 `GET` 请求允许进入缓存命中链路，按请求起始偏移定位并预取目标 `64 KiB` OFC 数据块（写路径仍只缓存完整 `200` 等非分片响应，`206` 与带 `Content-Range` 响应不入库；对分片或已压缩响应跳过下游流式 Gzip）。
* **路由缓存策略（`cache_policy`）匹配**：

| `cache_policy` | 含义 | 默认 | 兼容说明 |
| :--- | :--- | :--- | :--- |
| **`static`** | 仅匹配内置静态扩展名列表（不含 `html`、`htm`、`json`） | **是** | 大小写不敏感匹配 |
| **`all`** | 不限制扩展名与路径（高级选项，须源站正确声明 `Cache-Control`） | 否 | 历史路由配置 `url` 在 API 读写与快照编译时规范化为 `all` |
| **`suffix`** | 自定义扩展名后缀列表（`cache_rules`） | 否 | 至少配置 1 项扩展名 |
| **`path_prefix`** | 自定义路径前缀列表（`cache_rules`） | 否 | 以 `/` 开头 |
| **`path_exact`** | 自定义精确路径列表（`cache_rules`） | 否 | 以 `/` 开头 |

内置 `static` 默认扩展名集合（来自 `internal/openflare/edgeconfig/types.go` / `components/edge/src/protocol/config.rs`）：

```text
css js mjs map
ico cur gif jpg jpeg png webp avif svg svgz
ttf otf woff woff2 eot
mp3 mp4 webm ogg flac
wasm pdf
zip 7z gz tar
```

> [!NOTE]
> 边缘缓存默认采用保守的「遵循源站明确的共享缓存指令」（`origin_explicit`）策略：保留原 Cookie 单次回源（无匿名探测重试），仅当源站返回 `200`、MIME 匹配、显式声明 `public` 或 `s-maxage` 且无 `Set-Cookie`/`private`/`no-store`/`Vary: Cookie`/不支持的 `Vary` 时才写入共享副本。站点可通过 `cache_share_scope` 切换为「指定公开资源范围」（`public_paths`，去 Cookie 回源并应用分类默认 TTL：内容哈希资源 7 天、字体 24 小时、其他静态资源 2 小时）或「受边缘访问规则保护的共享资源」（`edge_protected`），并通过优先级最高的 `cache_exclude_paths` 跳过读写缓存。

**升级前检查静态站点。** 旧版部分静态资源可以使用默认两小时有效期。升级后，未配置共享范围的规则按 `origin_explicit` 执行。没有缓存头、只有 `max-age` 或只有 `Expires` 的资源会持续回源。建议先检查源站响应和预计带宽。

1. 对允许跨用户共享的资源，让源站返回 `Cache-Control: public, max-age=3600` 或 `Cache-Control: s-maxage=3600`。
2. 如果源站无法改动，在 **网站管理 → 站点详情 → 缓存 → 共享范围** 选择 **指定公开资源范围**，只添加确认无需业务 Cookie 的目录，例如 `/assets/`。将用户文件目录加入排除列表。公开目录会去除 Cookie 回源。
3. 用相同地址请求两次。确认第二次命中，再检查缓存分析中的未缓存原因。仍有 `shared_cache_not_declared` 时检查共享声明及目录范围，出现 `content_type_mismatch` 时检查扩展名和响应类型。

内置静态扩展名均有对应的 MIME 校验。Source Map 支持 JSON 或二进制类型，ZIP、7z、tar 和 gzip 支持各自的压缩格式及通用二进制类型。字体支持常见的旧版 MIME 名称。返回 HTML 的压缩包地址仍会被拒绝。默认静态策略下，带业务 Cookie 的压缩包、Source Map、PDF 和音视频请求仍跳过缓存，明确配置的公开目录除外。

### 2.2 响应侧可缓存性与默认 TTL（Stage B）

请求通过准入后，Edge 检查回源响应并把符合条件的对象保存到 OFC。

* 带 `Set-Cookie`、`Vary: *`、`private` 或 `no-store` 的响应，以及 `206` 和带 `Content-Range` 的响应，跳过缓存。客户端的 `no-store` 请求绕过本机和邻居缓存。源站的 `no-cache` 响应可保存供条件验证，每次复用前都必须成功验证。
* 缓存键包含站点配置摘要、对象大小限制、协议、Host 和完整 URI（含查询串）。Compute 还隔离部署及发布代次。`Vary` 指定需要区分的请求头。修改单个站点时，只切换该站点的缓存键。
* **回源并发锁**：通过全局 `CacheLock`（60 秒超时、配合性能策略 `cache_lock_wait_timeout` 与 `cache_max_lock_retries`）合并回源，抑制缓存击穿；单对象上限同时受性能策略 `cache_max_object_mib` 与存储容量限制（磁盘模式下受节点内存预算 1/4 上限约束）。
* 本机和邻居使用同一份缓存年龄。Edge 按上游 `Age`、`Date` 和响应时间计算剩余寿命。源站返回 `304` 时，用本次验证的 `Age` 和 `Date` 重新计算。允许使用陈旧响应时，普通站点的后台刷新和回源错误窗口默认各为 60 秒，可由源站指令调整。`no-cache`、`must-revalidate`、`proxy-revalidate` 和 `s-maxage` 响应到期后必须成功验证。
* `only-if-cached` 只使用可直接复用的缓存响应，未命中返回 `504`。`304` 显式改变 `Vary` 时，本次验证的响应随附新规则，原 URL 的旧变体失效，后续请求按新规则重新填充。

普通反向代理使用 `origin_explicit`（默认）时，Edge 不会移除 `Cookie` 做匿名探测或二次重试，也不会为未声明 `public` / `s-maxage` 的响应赋予默认 TTL（记录原因码 `shared_cache_not_declared`）。

管理员将 `cache_share_scope` 设为 `public_paths` 并添加确认公开的目录前缀后，仅命中这些前缀的请求会在回源前移除 `Cookie`，并在源站未指定缓存有效期时按分类应用默认 TTL（`200` 且匹配静态 MIME 校验）：

| 资源类型 | 默认 Edge TTL（仅 `public_paths`） |
| :--- | :--- |
| 内容哈希版本资源 | `7d`（604800s） |
| 字体（`woff` / `woff2` / `ttf` / `otf` / `eot`） | `24h`（86400s） |
| JS、CSS、图片、WebAssembly 等 | `2h`（7200s） |

`Vary` 仅允许 `Accept-Encoding`、`Accept`、`Accept-Language`、`Origin` 与 `Referer`。`Vary: Cookie`（`vary_cookie`）、`Vary: X-Real-IP`/`X-Forwarded-For`（`vary_client_ip`）、`Vary: *`（`vary_all`）及其他未识别字段（`vary_unsupported`）一律拒绝写入共享缓存。

Edge 按 `Referer` 的协议、主机名和有效端口区分缓存。同源页面的路径和查询串可以不同，默认端口与省略端口等价。未携带 `Referer` 的请求单独缓存。`Origin` 请求头仍单独参与缓存键计算。回源时保留完整的 `Referer`。

缓存键使用 `shared-cache-v5`，绑定回源配置、共享规则和内容变体。每次请求先执行最新 WAF、站点认证及签名检查，再查询本机或邻居。签名请求与普通请求使用独立的键，轮换密钥、调整 IP 组或 WAF 规则不会使无关资源失效。源站返回 `401` 或 `403` 时不返回陈旧副本，并立即失效已有旧条目。

---

## 3. 代码与配置实现面

| 组件 | 路径 |
| :--- | :--- |
| 边缘缓存键、准入、TinyUFO 内存/磁盘与后台清理 | `components/edge/src/proxy/cache.rs`、`components/edge/src/proxy/mod.rs` |
| 性能策略存储参数与启动校验 | `components/edge/src/runtime/performance.rs` |
| 路由缓存策略校验与 `url → all` 规范化 | `internal/apps/openflare/proxy_route/helpers.go` |
| 快照编译默认扩展名注入 | `internal/openflare/edgeconfig/`、`internal/controlplane/publication/snapshot.go` |
| 控制台缓存策略面板 | `frontend/app/(main)/proxy-routes/detail/components/cache-section.tsx` |

## 4. OFC 存储后端设计

**OFC 直接实现当前锁定的 Pingora 0.9.1 `pingora::cache::storage::Storage`。** Edge 的 `EdgeCache` 将 `HttpStorage` 接入 `session.cache.enable(...)`。现有 OpenFlare 规则与 Pingora 继续处理请求和响应准入、缓存键及 `Vary`、回源合并、条件验证和陈旧响应。OFC 负责分层存储、字节配额、读者引用保护与记录代次。[OFC 缓存框架](./edge-artifact-cache-framework.md)

HTTP 正文和 Pages 使用同一套 `openflare-ofc` 存储引擎，共享 `64 KiB` 分块、TinyUFO L1 内存热层和分段 LRU（SLRU）连续磁盘段（总容量用满前充分填充试用区与保护区，盘忙或未挂载时写路径自动降级写入 L1 内存）。HTTP 与 Pages 各自使用独立的块命名空间。默认持久磁盘配额为 `500 MiB`，L1 内存默认 `0 MiB`（低配节点复用内核页缓存）。对象目录内存上限随总容量在 `4 MiB–64 MiB` 缩放。填充按块写入，容量不足或内容未收全时放弃本地入库，已拉取的响应可回退为瞬态 `Hit` 或直通交付用户。命中的读者固定块引用，按块读取并避免重复占用磁盘信号量。

HTTP 对象目录按字节计费，空间不足时优先淘汰最久未访问的条目。即使超过 48 小时没有访问，只要索引和正文仍在，Edge 就能按原有效期复用响应。读取不会延长有效期。过期条目仍可提供 `ETag` 或 `Last-Modified` 供条件验证，能否返回陈旧响应取决于原有策略。

主动删除、过期及 `304` 更新使用 `CacheEntryId`、元数据修订与每资源原子代次围栏校验。失效时撤销在途填充的提交资格，旧的重验证或远端回填结果无法覆盖新条目。OFC 的 HTTP 对象目录常驻内存，重启或平滑重载期间自动重试磁盘锁并从冷缓存重建。

### Pingora 接口映射

| 接口 | OFC 实现 |
| --- | --- |
| `Storage::lookup` / `HandleHit` | 先按本机 `CompactCacheKey` 与 `Vary` 查索引，固定块引用并结合 `Range` 预取目标块（内存热点绕过磁盘信号量，磁盘首块限时 `20 ms`）。本机未命中且允许分布式读时，向 `<20ms` 1-hop HRW 邻近节点发起 `http-cache.v3/get`（仅对 `primary` 做 HRW、对端未命中次级槽位时回查主槽位匹配 `variance`），并通过二进制 `WireHttpMeta` 与 `RemoteMeshHit` 标记实现 `HIT_MESH` 观测。 |
| `get_miss_handler` / `HandleMiss` | 回源响应按 `64 KiB` 分块暂存。收到完整响应且资源代次未失效、长度符合准入后才由 `finish` 原子发布元数据和数据引用，并发请求由 Pingora 的 `CacheLock` 合并。 |
| `update_meta` | 使用 `CacheMeta` 自带序列化。命中时通过 `CacheMeta::extensions` 携带原条目身份和代次，`304` 只更新仍匹配的元数据，继续引用已有响应体。被替换或删除的条目不能被晚到的 `304` 恢复。 |
| `purge` / `expire` | 用 `CacheEntryId` 区分同键新旧记录，精确删除只作用于给定条目。主动失效同步撤下本地映射并推进资源围栏，拒绝旧代次的填充提交；单纯标陈旧时保留响应体交由 Pingora 重验证。 |

### HTTP 缓存与失效边界

HTTP 缓存条目由处理请求的 Edge 按源站新鲜度与 `Vary` 独立管理。写请求收到源站成功/重定向响应（含 RFC 9111 §4.4 同源 `Location` / `Content-Location`）、或 `304` 改变 `Vary`/触发不可缓存头时，处理请求的 Edge 清除本地全部变体、撤销在途填充，并向同互联组内**所有符合选路条件的一跳 `Cache` 邻居**异步广播 `http-cache.v3/invalidate`（不设 `<20ms` RTT 过滤，防止链路抖动导致旧缓存“读回复活”）。该异步广播为 best-effort 最终一致语义；强一致更新仍依赖源站声明 `no-cache` 与 `ETag`/`Last-Modified` 条件验证。[HTTP 缓存失效语义](https://www.rfc-editor.org/rfc/rfc9111.html#section-4.4)

一个 Edge 只启动一个失效调度器。请求处理线程把路由 ID 和资源摘要放进容量为 1,024 的内存队列，不等待网络。调度器取出当前已有的通知，每批最多 512 条，按「路由 ID + 资源摘要」去重，不等凑满再发送。每个邻居最多同时发送 4 批，慢邻居另存最多 512 个待发键。已发送的键不参与去重，否则两次写入间重新填充的内容可能漏清。

同一调度器最多保留 48 个仍有在途调用的邻居，允许两组各 24 个邻居交接。超出队列、待发键或邻居上限时跳过超额通知并记录告警，不扩大清理范围。断联、过载、RPC 失败或进程退出后，漏收通知的邻居可能继续提供旧副本，直到过期、重验证或下次成功失效。请同步升级全部组件；HTTP 缓存的查询和失效共用新版服务，节点不会回退到旧协议。

### 验收与故障校验

1. **多层命中与隔离。** 核对本地 L1 内存热点在磁盘 `hits` 与 `peer_gets` 信号量打满时仍不阻塞、SLRU 满容前可占满 100% 磁盘配额并在冷扫描时保护 80% 保护区、写盘繁忙时可平滑降级至 L1 内存或瞬态返回跨节点 `Hit`。
2. **协议与一致性。** 核对 `Vary` 主从槽位跨节点对称命中、二进制 `WireHttpMeta` 大响应头兼容、`Range` 分片与 Gzip 互斥、`Age`/相对 TTL 换算、`304` 失效驱动与跨节点写失效围栏。
3. **故障降级。** 演练半写取消、盘满/盘忙、节点隔离撤销与平滑重载锁接管，确保异常时始终回源保可用而非返回错误。

签名 URL 独立于缓存开关。控制面拒绝发布空白、字段不明或签名开关缺失等损坏的高级配置，节点继续使用上一份有效快照。签名校验和缓存筛选均对参数名解码一次，保留的参数原文、顺序和重复项不变。清理日志仅用请求编号关联，不记录目标 URL。

## 5. 主动缓存清理与缓存分析

### 5.1 主动缓存清理（`site` / `prefix` / `url`）

管理员可在站点详情的 **缓存** 页签发起主动清理（`POST /api/v1/d/proxy-routes/:id/cache/purge`）。指令经 `internal/listener` 域事件解耦后由 `websocket.BroadcastCachePurge` 向本机及 Redis `edge:cache_purge` 订阅副本上的所有在线 Edge 节点下发 `cache_purge` 消息。

三种清理均可指定 `host`。省略时覆盖当前规则的全部绑定域名。例如提交 `{"mode":"url","host":"img.example.com","target":"/logo.png"}` 只清理该域名的对应资源。通配符绑定应填写实际命中的单级子域名。主控拒绝未绑定域名、通配符本身和带端口的输入，重连补偿沿用原域名范围。

节点在请求绑定时按路由和规范化目标建立反向索引，覆盖已缓存变体和在途填充。精确 URL 通过目标定位资源，前缀和全部路径清理只遍历该路由的目标。指定域名时按域名生成资源标识并校验，其他域名的在途填充仍可提交。

每条路由的三种清理共用单调递增的 `cache_purge_generation`。控制面在同一事务中保存序号和最近 16 条清理记录，提交后才广播。接口成功表示主控已记录请求。主控按请求编号记录各副本的入队数量、投递失败节点和在线节点的执行回执。断连期间节点仍可能返回旧对象，恢复同步后通过站点快照补偿。

- `site` 清除所选域名的所有路径。未指定域名时推进整条路由的围栏。
- `prefix` 对原始、百分号解码和规范化路径执行前缀边界匹配。
- `url` 按目标路径的签名和查询参数规则匹配。可直接提交带追踪参数或已过期签名的原始路径与查询串，写请求返回的同源 `Location` 和 `Content-Location` 也使用这一规则。持久化记录不含查询串，补偿带查询串的清理时会删除该路径的全部查询变体。

节点忽略已消费的序号。序号出现缺口时清空受影响路由的所有域名。补偿路径超过 4096 字节时按全部路径清理。清理序号不参与内容摘要。Mesh 的 `http-cache.v3/get` 仅在双方已消费相同的路由序号时返回对象，防止漏收节点回填旧副本。请同步升级主控和所有 Edge。

清理前启动的在途回源填充在 `finish` 校验 `ResourceStamp`（同时检查资源代次与路由代次）失败后会被拒绝入库，防止旧响应覆盖清理结果。

### 5.2 缓存分析指标

`GET /api/v1/d/access-logs/cache-analytics`（基于 `logstore.AccessLogStore.CacheAnalytics`，同时支持 ClickHouse、PostgreSQL 与 SQLite，域名筛选走 `ExactHost` 精确匹配）在选定时间窗口与可选 `node_id`/`host` 过滤条件下输出：

报表统计反向代理 HTTP 缓存，排除独立的 Pages 块缓存状态。新日志包含是否发起上游请求（`origin_fetched`）和上游响应正文大小（`origin_bytes`）。`origin_fetched` 在上游建连成功、准备发送请求时标记，建连阶段失败并由 `stale-if-error` 兜底的请求不计入回源。每个访客请求最多计一次回源，重试不重复计数。正文大小使用代理记录的上游载荷，不含 HTTP 头、TLS 或请求体。旧日志没有回源标记，只参与可由原有字段确定的指标，不能据此还原历史回源量。

| 指标 | 计算方法 |
| --- | --- |
| 全站请求命中率 | 无需回源的本机请求和邻居命中数除以 HTTP 请求总数。重验证及回源后返回陈旧副本的请求不算命中。 |
| 可缓存请求命中率 | 同一命中数除以命中、未命中、过期、重验证、回源后返回陈旧副本及因缺少共享声明或新鲜度未入库的请求数之和。明确私有、禁止存储、会话和请求头拒绝等不计入。 |
| 带宽命中率 | 缓存提供的下行正文大小除以全部下行正文大小。源站返回 304 并复用缓存正文时，计一次回源，回源正文为零，缓存正文计入流量命中。 |
| 本机与邻居占比 | 本机和邻居分别占无需回源的命中请求的比例。 |
| 重复回源排行 | 按域名和路径分组，仅列出至少两次实际回源的资源，按次数、上游正文总字节数排序。最近原因取最后一次带未缓存原因的回源记录，同一时间用日志 ID 决定顺序。 |

`unrecognized_request_header` 表示请求头未通过缓存白名单。只有上游响应需要鉴权时才使用 `origin_auth_required`。

## 6. 第三阶段：灵活缓存键与边缘签名 URL 验证（`site-cache-advanced-v1`）

### 6.1 灵活缓存键

通过 `of_proxy_routes.cache_advanced_json` 的 `cache_key` 对象配置：

- **`query_mode` / `query_params`**：支持 `include_all`（默认，保留全部查询参数）、`ignore_all`（忽略全部查询参数）、`ignore_list`（忽略精确参数名或 `prefix*` 前缀通配符，如 `utm_*`）与 `include_list`（仅保留指定参数）。该规范化仅作用于缓存键，回源请求保留完整查询串。
- **`extra_vary_headers`**：最多允许 8 个安全的自定义请求头参与 `Vary` 与请求头放行校验；前后端与 Edge 三端均强制拒绝 `*`、`cookie`、`authorization`、`proxy-authorization`、`x-real-ip`、`x-forwarded-for`、`forwarded`、`user-agent`。

### 6.2 边缘签名 URL 验证（严格 Fail-Closed）

在 Stage 1（`basic_auth` 之后、缓存查询与回源之前）执行 HMAC-SHA256 校验，即使站点未开启缓存也可独立启用：

- **签名原文**：默认 `{path}\n{expires}`；开启 `bind_client_ip` 时为 `{path}\n{expires}\n{client_ip}`，输出小写十六进制 HMAC-SHA256。
- **严格校验**：拒绝缺失或重复的签名/过期参数、路径穿越（含百分号解码）、过期（允许 `0–300` 秒 `clock_skew_sec`）及签名不匹配；失败一律直接返回 `403` 并记录 `cache_reason = signed_resource`，不读取缓存或陈旧响应。
- **缓存键剥离与安全约束**：仅在签名校验**通过后**才从缓存键移除 `sign_param`/`expires_param`（不修改回源请求），允许不同有效签名链接共享同一份缓存对象，同时强制禁用该请求的陈旧响应复用（`SWR=0`、`SIE=0`、`should_serve_stale=false`）。
- **凭据安全**：控制台 API 仅返回 `has_secret` 布尔值，永不回显 `secret`；更新时留空保留原密钥，关闭功能时自动清空密钥。旧签名在轮换密钥后无法通过验证。
