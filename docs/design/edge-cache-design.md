# 边缘缓存策略设计

OpenFlare Edge（`components/edge/src/proxy/cache.rs` 与 `components/edge/src/proxy/cache/ofc.rs`）基于共享 `openflare-ofc` 引擎实现 TinyUFO 内存热缓存及分段 LRU 磁盘存储，结合节点性能策略开关与站点规则（Proxy Route）策略实现可控的本机与 `<20ms` 分布式 HTTP 响应缓存。访问日志中的 `cache_status` 字段定义见 [OpenFlare Edge 上报协议与观测数据模型](./observability-data-model.md#25-access_logsl1-业务明细与被动链路观测)。

---

## 1. 双层开关与缓存作用域

进入边缘缓存链路须同时满足以下控制条件：

1. **节点性能策略（`cache_enabled`）**：控制 `EdgeCache` 存储是否启用于当前节点；关闭时整台节点跳过缓存查写。
2. **站点路由开关（`route.cache_enabled`）**：控制该反向代理路由是否参与缓存；关闭时直接回源。
3. **功能互斥边界**：启用站点认证（`site_auth_ttl_hours != 0`）或 HTTP Basic Auth 的站点跳过响应缓存；Pages 静态资源直接由 `components/edge/src/pages/` 凭 `ETag`/`Range` 本地服务，不经过代理缓存层。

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
> 「标准静态资源」默认让普通 Cookie 请求与匿名请求复用公开文件。带请求体或未识别请求头（例如自定义身份头）的请求跳过缓存。带 Cookie 访问 PDF、压缩包、音视频、源映射文件等其他类型时，Edge 直接回源。

### 2.2 响应侧可缓存性与默认 TTL（Stage B）

请求通过准入后，Edge 检查回源响应并把符合条件的对象保存到 OFC。

* 带 `Set-Cookie`、`Vary: *`、`private` 或 `no-store` 的响应，以及 `206` 和带 `Content-Range` 的响应，跳过缓存。客户端的 `no-store` 请求绕过本机和邻居缓存。源站的 `no-cache` 响应可保存供条件验证，每次复用前都必须成功验证。
* 缓存键包含站点配置摘要、对象大小限制、协议、Host 和完整 URI（含查询串）。Compute 还隔离部署及发布代次。`Vary` 指定需要区分的请求头。修改单个站点时，只切换该站点的缓存键。
* **回源并发锁**：通过全局 `CacheLock`（60 秒超时、配合性能策略 `cache_lock_wait_timeout` 与 `cache_max_lock_retries`）合并回源，抑制缓存击穿；单对象上限同时受性能策略 `cache_max_object_mib` 与存储容量限制（磁盘模式下受节点内存预算 1/4 上限约束）。
* 本机和邻居使用同一份缓存年龄。Edge 按上游 `Age`、`Date` 和响应时间计算剩余寿命。源站返回 `304` 时，用本次验证的 `Age` 和 `Date` 重新计算。允许使用陈旧响应时，普通站点的后台刷新和回源错误窗口默认各为 60 秒，可由源站指令调整。`no-cache`、`must-revalidate`、`proxy-revalidate` 和 `s-maxage` 响应到期后必须成功验证。
* `only-if-cached` 只使用可直接复用的缓存响应，未命中返回 `504`。`304` 显式改变 `Vary` 时，本次验证的响应随附新规则，原 URL 的旧变体失效，后续请求按新规则重新填充。

源站没有提供显式有效期时，默认 TTL 仅适用于后缀匹配的静态资源。HTML 响应和临时跳转需要源站声明有效期。

普通反向代理使用「标准静态资源」时，JS、MJS、CSS、常用图片、字体和 WebAssembly 文件默认跨用户共享。首次获取和重新验证共享文件时，Edge 移除 `Cookie`，保留原有的来源头和访客 IP 转发规则。只有源站返回 `200`、扩展名与 `Content-Type` 相符且满足上述缓存条件，Edge 才保存文件。源站声明的有效期和 `Vary` 仍然生效。

Edge 按 `Referer` 的协议、主机名和有效端口区分缓存。同源页面的路径和查询串可以不同，默认端口与省略端口等价。未携带 `Referer` 的请求单独缓存。`Origin` 请求头仍单独参与缓存键计算。回源时保留完整的 `Referer`。

若防盗链规则需要检查来源页的路径或查询串，源站应在可缓存的响应中声明 `Vary: Referer`。Edge 会按完整的来源地址区分这些响应。源站在 `Vary` 中指定 `X-Real-IP` 或 `X-Forwarded-For` 时，Edge 不缓存该响应。若源站需要逐次校验 IP、签名有效期或访问权限，请对相应路径禁用缓存。

如果匿名响应要求登录、禁止共享、类型不符或声明 `Vary: Cookie`，Edge 会为带 Cookie 的请求按原会话重试一次。重试预算不足时，Edge 直接按原会话回源。只有源站明确返回 `Vary: Cookie`，Edge 才允许保存带 Cookie 回源的响应，且只供本节点相同 Cookie 的请求使用。已知按 Cookie 区分的文件可直接按原会话回源。

如果同一 URL 会根据登录状态返回不同内容，请在匿名响应和登录响应上都声明 `Vary: Cookie`，或对该路径禁用缓存。否则，登录用户也可能看到已缓存的匿名版本。涉及个人信息的响应应明确返回 `Cache-Control: private` 或 `no-store`。

| 响应状态码 | 默认 Edge TTL |
| :--- | :--- |
| `200`, `301` | `7200s`（120 分钟） |
| `404`, `410` | `30s` |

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
| `Storage::lookup` / `HandleHit` | 先按本机 `CompactCacheKey` 与 `Vary` 查索引，固定块引用并结合 `Range` 预取目标块（内存热点绕过磁盘信号量，磁盘首块限时 `20 ms`）。本机未命中且允许分布式读时，向 `<20ms` 1-hop HRW 邻近节点发起 `http-cache.v2/get`（仅对 `primary` 做 HRW、对端未命中次级槽位时回查主槽位匹配 `variance`），并通过二进制 `WireHttpMeta` 与 `RemoteMeshHit` 标记实现 `HIT_MESH` 观测。 |
| `get_miss_handler` / `HandleMiss` | 回源响应按 `64 KiB` 分块暂存。收到完整响应且资源代次未失效、长度符合准入后才由 `finish` 原子发布元数据和数据引用，并发请求由 Pingora 的 `CacheLock` 合并。 |
| `update_meta` | 使用 `CacheMeta` 自带序列化。命中时通过 `CacheMeta::extensions` 携带原条目身份和代次，`304` 只更新仍匹配的元数据，继续引用已有响应体。被替换或删除的条目不能被晚到的 `304` 恢复。 |
| `purge` / `expire` | 用 `CacheEntryId` 区分同键新旧记录，精确删除只作用于给定条目。主动失效同步撤下本地映射并推进资源围栏，拒绝旧代次的填充提交；单纯标陈旧时保留响应体交由 Pingora 重验证。 |

### HTTP 缓存与失效边界

HTTP 缓存条目由处理请求的 Edge 按源站新鲜度与 `Vary` 独立管理。写请求收到源站成功/重定向响应（含 RFC 9111 §4.4 同源 `Location` / `Content-Location`）、或 `304` 改变 `Vary`/触发不可缓存头时，处理请求的 Edge 清除本地全部变体、撤销在途填充，并向同互联组内**所有符合选路条件的一跳 `Cache` 邻居**异步广播 `http-cache.v2/invalidate`（不设 `<20ms` RTT 过滤，防止链路抖动导致旧缓存“读回复活”）。该异步广播为 best-effort 最终一致语义；强一致更新仍依赖源站声明 `no-cache` 与 `ETag`/`Last-Modified` 条件验证。[HTTP 缓存失效语义](https://www.rfc-editor.org/rfc/rfc9111.html#section-4.4)

一个 Edge 只启动一个失效调度器。请求处理线程把路由 ID 和资源摘要放进容量为 1,024 的内存队列，不等待网络。调度器取出当前已有的通知，每批最多 512 条，按「路由 ID + 资源摘要」去重，不等凑满再发送。每个邻居最多同时发送 4 批，慢邻居另存最多 512 个待发键。已发送的键不参与去重，否则两次写入间重新填充的内容可能漏清。

同一调度器最多保留 48 个仍有在途调用的邻居，允许两组各 24 个邻居交接。超出队列、待发键或邻居上限时跳过超额通知并记录告警，不扩大清理范围。断联、过载、RPC 失败或进程退出后，漏收通知的邻居可能继续提供旧副本，直到过期、重验证或下次成功失效。请同步升级全部组件；HTTP 缓存的查询和失效共用新版服务，节点不会回退到旧协议。

### 验收与故障校验

1. **多层命中与隔离。** 核对本地 L1 内存热点在磁盘 `hits` 与 `peer_gets` 信号量打满时仍不阻塞、SLRU 满容前可占满 100% 磁盘配额并在冷扫描时保护 80% 保护区、写盘繁忙时可平滑降级至 L1 内存或瞬态返回跨节点 `Hit`。
2. **协议与一致性。** 核对 `Vary` 主从槽位跨节点对称命中、二进制 `WireHttpMeta` 大响应头兼容、`Range` 分片与 Gzip 互斥、`Age`/相对 TTL 换算、`304` 失效驱动与跨节点写失效围栏。
3. **故障降级。** 演练半写取消、盘满/盘忙、节点隔离撤销与平滑重载锁接管，确保异常时始终回源保可用而非返回错误。
