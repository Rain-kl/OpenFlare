# 边缘缓存策略设计

OpenFlare Edge（`edge/src/proxy/cache.rs`）通过 `pingap-cache` 接入 TinyUFO 内存缓存及可选磁盘持久化存储，结合节点性能策略开关与站点规则（Proxy Route）策略实现可控的 HTTP 响应缓存。访问日志中的 `cache_status` 字段定义见 [OpenFlare Edge 上报协议与观测数据模型](./observability-data-model.md#25-access_logsl1-业务明细与被动链路观测)。

---

## 1. 双层开关与缓存作用域

进入边缘缓存链路须同时满足以下控制条件：

1. **节点性能策略（`cache_enabled`）**：控制 `EdgeCache` 存储是否启用于当前节点；关闭时整台节点跳过缓存查写。
2. **站点路由开关（`route.cache_enabled`）**：控制该反向代理路由是否参与缓存；关闭时直接回源。
3. **功能互斥边界**：启用站点认证（`site_auth_ttl_hours != 0`）或 HTTP Basic Auth 的站点跳过响应缓存；Pages 静态资源直接由 `edge/src/pages/` 凭 `ETag`/`Range` 本地服务，不经过代理缓存层。

---

## 2. 两阶段缓存判定（`edge/src/proxy/cache.rs`）

### 2.1 请求侧准入（Stage A）

收到请求后，`EdgeCache::enable` 执行以下准入检查，任一条件不满足则跳过缓存查写（最终记录为 `BYPASS` 或 `-`）：

* **方法限制**：仅缓存 `GET` 请求；`HEAD`、`POST` 等非 `GET` 方法直接旁路。
* **敏感/分片/升级请求头旁路**：携带 `Authorization`、`Upgrade`（如 WebSocket）或 `Range` 请求头的请求直接跳过缓存，避免凭据内容错配或分片状态污染。
* **路由缓存策略（`cache_policy`）匹配**：

| `cache_policy` | 含义 | 默认 | 兼容说明 |
| :--- | :--- | :--- | :--- |
| **`static`** | 仅匹配内置静态扩展名列表（不含 `html`、`htm`、`json`） | **是** | 大小写不敏感匹配 |
| **`all`** | 不限制扩展名与路径（高级选项，须源站正确声明 `Cache-Control`） | 否 | 历史路由配置 `url` 在 API 读写与快照编译时规范化为 `all` |
| **`suffix`** | 自定义扩展名后缀列表（`cache_rules`） | 否 | 至少配置 1 项扩展名 |
| **`path_prefix`** | 自定义路径前缀列表（`cache_rules`） | 否 | 以 `/` 开头 |
| **`path_exact`** | 自定义精确路径列表（`cache_rules`） | 否 | 以 `/` 开头 |

内置 `static` 默认扩展名集合（来自 `internal/openflare/edgeconfig/types.go` / `edge/src/protocol/config.rs`）：

```text
css js mjs map
ico cur gif jpg jpeg png webp avif svg svgz
ttf otf woff woff2 eot
mp3 mp4 webm ogg flac
wasm pdf
zip 7z gz tar
```

> [!NOTE]
> 请求携带常规站点 Cookie 时，请求侧**不会**单纯因 Cookie 跳过 `static` 等可缓存路径；个性化防泄密由响应侧的 `Set-Cookie` 与源站 `Cache-Control` 闸门保证。

### 2.2 响应侧可缓存性与默认 TTL（Stage B）

请求通过准入后，Edge 检查回源响应并把符合条件的对象保存到 OFC。

* 带 `Set-Cookie`、`Vary: *`、`private` 或 `no-store` 的响应，以及 `206` 和带 `Content-Range` 的响应，跳过缓存。客户端的 `no-store` 请求绕过本机和邻居缓存。源站的 `no-cache` 响应可保存供条件验证，每次复用前都必须成功验证。
* 缓存键包含站点配置摘要、对象大小限制、协议、Host 和完整 URI（含查询串）。Compute 还隔离部署及发布代次。`Vary` 指定需要区分的请求头。修改单个站点时，只切换该站点的缓存键。
* **回源并发锁**：通过全局 `CacheLock`（60 秒超时、配合性能策略 `cache_lock_wait_timeout` 与 `cache_max_lock_retries`）合并回源，抑制缓存击穿；单对象上限同时受性能策略 `cache_max_object_mib` 与存储容量限制（磁盘模式下受节点内存预算 1/4 上限约束）。
* 本机和邻居使用同一份缓存年龄。Edge 按上游 `Age`、`Date` 和响应时间计算剩余寿命。源站返回 `304` 时，用本次验证的 `Age` 和 `Date` 重新计算。允许使用陈旧响应时，普通站点的后台刷新和回源错误窗口默认各为 60 秒，可由源站指令调整。`no-cache`、`must-revalidate`、`proxy-revalidate` 和 `s-maxage` 响应到期后必须成功验证。
* `only-if-cached` 只使用可直接复用的缓存响应，未命中返回 `504`。`304` 显式改变 `Vary` 时，本次验证的响应随附新规则，原 URL 的旧变体失效，后续请求按新规则重新填充。

源站没有提供显式有效期时，默认 TTL 仅适用于后缀匹配的静态资源。HTML 响应和临时跳转需要源站声明有效期。

| 响应状态码 | 默认 Edge TTL |
| :--- | :--- |
| `200`, `301` | `7200s`（120 分钟） |
| `404`, `410` | `30s` |

---

## 3. 代码与配置实现面

| 组件 | 路径 |
| :--- | :--- |
| 边缘缓存键、准入、TinyUFO 内存/磁盘与后台清理 | `edge/src/proxy/cache.rs`、`edge/src/proxy/mod.rs` |
| 性能策略存储参数与启动校验 | `edge/src/runtime/performance.rs` |
| 路由缓存策略校验与 `url → all` 规范化 | `internal/apps/openflare/proxy_route/helpers.go` |
| 快照编译默认扩展名注入 | `internal/openflare/edgeconfig/`、`internal/apps/openflare/config_version/snapshot.go` |
| 控制台缓存策略面板 | `frontend/app/(main)/proxy-routes/detail/components/cache-section.tsx` |

## 4. OFC 存储后端设计

**OFC 直接实现当前锁定的 Pingora 0.9.1 `pingora::cache::storage::Storage`。** Edge 的 `EdgeCache::open` 选择存储实现，再沿用 `session.cache.enable(...)`。现有 OpenFlare 规则与 Pingora 继续处理请求和响应准入、缓存键及 `Vary`、回源合并、条件验证和陈旧响应。OFC 负责存储、分层、配额和记录代次。节点启用 OFC 后，由它管理该命名空间的容量和淘汰，沿用现有站点开关、对象上限和日志状态。 [现有 Edge 接入](https://github.com/Rain-kl/OpenFlare/blob/8314d81b61a2db210e958c43094434c0876b7335/edge/src/proxy/cache.rs#L35-L110) · [Pingora 0.9.1 存储接口](https://github.com/cloudflare/pingora/blob/f86ffda5d3ae5c3baf5125682138b33b26c01b08/pingora-cache/src/storage.rs#L144-L252) · [OFC 缓存框架](./edge-artifact-cache-framework.md)

HTTP 正文和 Pages 使用同一套 OFC 存储，共享 `64 KiB` 分块、内存热层和连续磁盘段。HTTP 与 Pages 各自使用独立的块命名空间。默认持久存储容量为 `500 MiB`。对象目录和在途填充有限额。填充按块写入，容量不足、存储繁忙或内容未收全时放弃此次缓存，已发往用户的回源响应继续交付。整条响应完成后才发布对象目录。命中的读者固定一组块引用，按块读取，淘汰不会复用仍被读者持有的槽。

主动删除、过期及 `304` 更新使用对象代次和元数据修订校验。失效时撤销在途填充的提交资格，旧的重验证结果无法覆盖新条目。OFC 的 HTTP 对象目录常驻内存，重启后重新建缓存。原 Pingap 存储可继续作为默认后端，按节点选择切换。

现有 Pingap 磁盘后端已用 TinyUFO 作热层，区别在于磁盘命中使用 `fs::read` 读取整个对象，填充也在 `BytesMut` 中汇集整个响应。OFC 的目标是让首块先发、按窗口读写大对象，并通过统一字节配额控制高并发时的内存和磁盘峰值。 [Pingap 磁盘命中](https://github.com/vicanso/pingap/blob/a2c7975b1573afc8480efae58167bd0a362ed53c/pingap-cache/src/file.rs#L683-L729) · [Pingap 响应填充](https://github.com/vicanso/pingap/blob/a2c7975b1573afc8480efae58167bd0a362ed53c/pingap-cache/src/http_cache.rs#L429-L466)

### Pingora 接口映射

| 接口 | OFC 实现 |
| --- | --- |
| `Storage::lookup` / `HandleHit` | 用 Pingora 的完整键和变体查找，恢复 `CacheMeta`，固定活动记录。响应头发出前，在 20 ms 内读取首块。缺件、损坏或超时按未命中处理，继续尝试邻居或回源。命中后逐块发送正文。 |
| `get_miss_handler` / `HandleMiss` | 回源响应按块暂存，`write_body` 使用有界提交队列。收到完整响应且长度符合准入后才由 `finish` 原子发布元数据和数据引用。中断、超限或队列满则放弃缓存写入、释放预留，源站响应继续送达。首版保持 `support_streaming_partial_write=false`，并发请求由 Pingora 的 `CacheLock` 合并。 |
| `update_meta` | 使用 `CacheMeta` 自带序列化。命中时通过 `CacheMeta::extensions` 携带原条目身份和代次，`304` 只更新仍匹配的元数据，继续引用已有响应体。被替换或删除的条目不能被晚到的 `304` 恢复。 |
| `purge` / `expire` | 用 `CacheEntryId` 区分同键新旧记录，精确删除只作用于给定条目。主动失效同步撤下 L1 和 L2 映射，并拒绝旧代次的填充提交。单纯标陈旧时保留完整响应体，交由 Pingora 发起重验证。 |

Pingora 的重验证路径会把命中条目的扩展字段保留到 `update_meta`。适配层将其用于本机代次比对，磁盘只保存原生序列化的 HTTP 元数据、记录标识和数据引用。命中文件开始发送前取得完整记录的读取引用，避免响应中途被换出的槽覆写。读取时间和活跃引用总量均有预算，内存仅持有当前流式窗口。 [Pingora 具名缓存条目和读写接口](https://github.com/cloudflare/pingora/blob/f86ffda5d3ae5c3baf5125682138b33b26c01b08/pingora-cache/src/storage.rs#L255-L399) · [Pingora 重验证传递扩展字段](https://github.com/cloudflare/pingora/blob/f86ffda5d3ae5c3baf5125682138b33b26c01b08/pingora-cache/src/lib.rs#L1198-L1223) · [HTTP 元数据编解码](https://github.com/cloudflare/pingora/blob/f86ffda5d3ae5c3baf5125682138b33b26c01b08/pingora-cache/src/meta.rs#L852-L905)

上游写入路径会等待 `write_body` 和结束提交，因此缓存队列和完成等待都设小额度。拿不到额度就放弃该填充，沿用 Pingora 的缓存存储错误退化路径，不能把容量耗尽变成用户请求失败。小响应和元数据使用小记录，大响应连续写入并逐块读取，保留来源的 HTTP 字节表示和 `Content-Encoding`。首版继续旁路 `Range`，只提交完整响应，`206` 不作为整对象写入。 [Pingora 写入与提交](https://github.com/cloudflare/pingora/blob/f86ffda5d3ae5c3baf5125682138b33b26c01b08/pingora-proxy/src/proxy_cache.rs#L722-L759) · [HTTP 缓存的部分响应规则](https://www.rfc-editor.org/rfc/rfc9111.html#section-3.3)

### HTTP 区域共享条件

在站点启用 HTTP 缓存并建立 OFC QUIC 会话后，在主控系统参数 `ofc_policy` 的 `http_groups` 中按线路组填写 `route_ids` 和正整数 `generation`。每组最多 128 个站点。只给不同 Edge 获取到等价源站表示的站点开启共享。共享键覆盖线路组、站点配置摘要、组代次、协议、Host、完整 URI 和 `Vary` 变体。更新站点配置或组代次会切换相应的缓存键。 同组连接或已确认的区域链路变化时，Edge 会清除共享命名空间中的本地副本。升级期间，接收方跳过尚未声明此能力的旧版对端缓存。

共享适用于无 Cookie 或 Authorization 的 GET，包括只读缓存的 `only-if-cached` 请求。要求重新验证或跳过缓存的请求指令会限制邻居查读。只共享完整的 `200` 响应，源站须显式提供 `public` 和 `s-maxage` 或 `max-age`，且响应不得带 `Set-Cookie`、`private`、`no-store` 或 `no-cache`。共享支持 `Vary: Accept, Accept-Encoding, Accept-Language` 的组合。入口随缓存键发送这三个请求头的值，邻居按源站声明直接选中对应变体，入口沿用 Pingora 的规则复核。 [HTTP 变体匹配](https://www.rfc-editor.org/rfc/rfc9111.html#section-4.1)

入口最多等 50 ms 接收邻居的响应头与首块。首块未及时到达、对象过期或变体未命中时回源。命中后按 8 KiB 校验并逐块发送，发送过程中断时结束本次响应。接收端核对总长度与流结束标记后，在后台通过同一套 OFC 存储提交本机副本，沿用原缓存年龄和过期时间。该副本用于本机命中。每台节点同时最多四个导入和四个导出，各对象正文限 256 KiB，元数据限 8 KiB。采用整份快照摘要的旧版 Edge 使用旧缓存键，滚动更新期间新版会对未命中对象重新填充。

单机主动失效会封住该主键的远端读取，并阻止正在接收的旧副本落入索引。失效记录达到上限后，该节点暂停共享，直到缓存命名空间变化。全组清理以主控发布代次为准。 [OFC 区域查读](./edge-artifact-cache-framework.md#请求与切换)

写请求收到源站成功或重定向响应时，入口清除同一 Host 和 URI 的所有本机变体及在途旧填充。启用 OFC 共享的站点会向可达的同组边缘节点传播该资源的失效通知，入口最多等待 300 ms 确认。查询邻居时要求资源写入版本一致。当前链路不可达时，本地失效仍会执行，断线节点自身的旧副本按有效期失效。

### 验收与切换

1. **同流量对照。** 用当前 Pingap 内存和磁盘模式作基线，对照 OFC 磁盘模式及小额 L1。在相同资源和回源条件下比较各层字节命中率、首字节与完传 p95/p99、上游请求数、内存峰值和磁盘写放大。重点验证大对象、多小对象、扫描、热点切换和慢客户端。
2. **协议和故障验证。** 核对 `Vary`、`Age`、TTL、`304`、允许的陈旧窗口及授权旁路。演练半写取消、盘满、迟到的重验证和失效、低水位回收与 HTTP/1.1、HTTP/2 正常回源。目标是缓存故障时保持源站响应，缓存命中降低或维持尾延迟并满足节点硬预算。
3. **按节点切换。** 先选少量节点将主存储切至 OFC。沿用性能策略配置内存、磁盘和回源锁，切换双方各自使用独立目录，同一卷核算两边存量。节点随时可回到 Pingap，切换可能产生短时间冷缓存，按回源负载分批扩大。验证本机存储和失效后，再启用符合条件的区域共享。
