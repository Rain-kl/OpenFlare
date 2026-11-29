# 边缘计算与产物分发实现评审

评审核对了 OpenFlare 当前源码、锁定依赖及上游文档。优先采用已在仓库中的传输、存储和任务框架，再为产物格式、资源准入和执行语义补齐缺少的能力。

| 开发前须验证的决策 | 通过条件 |
| --- | --- |
| Pages 先支持固定部署的区间读 | 在本地和实际配置的对象存储或 CDN 路径验证 `206`、范围与包版本。同一部署的零缓存读取不扫整包。普通站点配置生效不等待 Pages 资源。 |
| OFC 先验证严格预算和尾延迟 | 512 MiB 级节点从零磁盘、零应用热块起测，再比较内核页缓存和 TinyUFO 热层。验证并发缓冲、段的物理分配、缩容和重启冷填充。 |
| Pingora 直接使用 OFC 存储 | 对照现有 Pingap 后端验证首块延迟、资源峰值、半写直通和各 HTTP 变体。完成本机切换验收后，再扩大区域共享。 |
| 内网计算先验证端到端转发 | 同一个 Gateway 上验证加密接入、调用范围和目标绑定。执行状态未知时各跳停止重试。在真实隧道注入回包中断，核对调用次数、缓冲总量和超时。 |
| 调度先保证版本就绪和准入 | 放置意图、执行器就绪租约和实时链路状态各自更新。执行器重启使旧就绪失效。所有候选均由本机最终资源准入。 |

设计落点见 [计算运行时](./edge-compute-design.md) · [异构节点调度](./edge-compute-placement-design.md) · [Pages 分发](./edge-artifact-cache-design.md) · [OFPD 格式](./ofpd-ofc-design.md) · [缓存框架](./edge-artifact-cache-framework.md)。

## 二次评审发现

| 优先级 | 实现缺口 | 验收条件 |
| --- | --- | --- |
| P0 | **计算链路的两段传输都要检查。** Gateway 当前直接收 HTTP，Relay 心跳固定报 `gateway_tls=false`。Relay 到 Connector 的同一服务会注册到各启用传输，WebSocket 未启用 TLS。 [Gateway 监听](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/gateway.rs#L182-L217) · [主控更新网关信息](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/apps/openflare/tunnel/protocol_relay.go#L282-L298) · [传输注册](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/rathole_mgr.rs#L101-L153) | Edge 通过通告的 HTTPS 或已认证的加密私网访问同一 Gateway。计算服务只在 Noise 上注册和转发，Noise 断开后只切到满足加密要求的路径。 |
| P0 | **现有网关鉴权与路由目录不足以隔离计算隧道。** 网关密钥按 Relay 共享，目录按普通隧道和在线 Attachment 生成。Connector 的目标仍由已启用的代理路由生成。 [Gateway 鉴权](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/gateway.rs#L253-L275) · [目录编译](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/apps/openflare/tunnel/routing.go#L38-L89) · [Connector 配置](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/apps/openflare/tunnel/protocol_connector.go#L224-L247) | 未授权的 Edge 在 Gateway 被拒绝。只向支持计算策略的版本发 Attachment，确认策略和固定目标已应用后再下发路径。验证旧版本、缺少策略或目标不匹配均无法转发。 |
| P0 | **Relay 与 Connector 都收全请求体，Relay 还会在转发出错时尝试下一连接。** Edge 的客户端重试设置对这两处行为不生效。 [Relay 转发](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/src/gateway.rs#L291-L316) · [Connector 转发](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/flared/src/ingress.rs#L340-L374) | 大小未知的并发请求在两跳都受单请求和总量约束。执行成功后断开回包，该调用只执行一次。只有确知未发送或收到执行器认证的未接受结果才切备。 |
| P1 | **发布序号只解决下发顺序。** 如果旧转换或加载任务最后完成时仍能激活，它会拿到新的发布序号并覆盖后发的更新或回滚。现有 Pages 来源发布已有提交时的版本和租约校验。 [来源提交约束](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/apps/openflare/pages/source_sync.go#L405-L478) | 旧任务晚于新发布或回滚完成时只登记准备结果。仅事务读到的当前意图可切换现役。主控的旧 `latest` 与新版 Pages 资源使用同一已激活部署。 |

区域缓存统一采用先查已有缓存、再由一个选定的同区节点填充的流程。函数 ZIP 首期复用 OFC 的选源、传输和配额，按整包校验；有逐块复用收益时再接块存储。 [区域取件与切换](./edge-artifact-cache-framework.md#请求与切换) · [函数产物的复用边界](./ofpd-ofc-design.md#复用到边缘计算)

## OFPD 部署文件

主线保留 [OFPD 单文件设计](./ofpd-ofc-design.md)，先与现有 ZIP、eStargz 对照随机读，再冻结格式。主控复用 Pages 的输入归档检查、规范化路径和容量限制，并沿用 `upload.Ingest` 保存生成物。Edge 复用 Zstandard 解码、SHA-256 和定长随机读。OpenFlare 维护路径与块的分页索引、可信发布描述和区间校验。 [Pages 归档校验](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/openflare/pagesarchive/inspect.go#L43) · [路径规范](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/openflare/pagesarchive/path.go#L15) · [Go SHA-256](https://pkg.go.dev/crypto/sha256) · [Edge 依赖](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/edge/Cargo.toml#L8-L40)

| 方案 | 用法 | 与 OFPD 的关系 |
| --- | --- | --- |
| Go `archive/zip`、现有 `pagesarchive` | 直接复用为输入解析 | `zip.NewReader` 接收 `io.ReaderAt`，`DataOffset` 能定位条目，`OpenRaw` 提供条目编码字节。普通 Deflate 条目由文件开头解码，条目 CRC-32 也无法认证任意逻辑块或索引页。现有 ZIP、Tar 系列、7z 输入沿各自的读取路径转换。 [Go ZIP API](https://pkg.go.dev/archive/zip#File.OpenRaw) · [Go ZIP 读取源码](https://go.dev/src/archive/zip/reader.go) · [Pages 归档读取](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/openflare/pagesarchive/list.go#L52) |
| `klauspost/compress/zstd`、`zstd` | 直接复用为编解码原语 | Go 已锁定 `klauspost/compress` v1.20.2，可用 `EncodeAll` 生成独立帧。Rust 的 `zstd` v0.14.4 已经由 Pingora 间接引入，Edge 直接调用时将其列为直接依赖。控制面与 Edge 通过固定样本核对编码参数和解码边界。 [Go 依赖](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/go.mod#L167) · [Cargo 锁文件](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/edge/Cargo.lock#L4343-L4365) · [Go `EncodeAll`](https://pkg.go.dev/github.com/klauspost/compress@v1.20.2/zstd#Encoder.EncodeAll) · [Rust 解码源码](https://github.com/gyscos/zstd-rs/blob/5c4970b9ca1735b1bb19008729d5f4538fbdbc23/src/stream/read/mod.rs) |
| eStargz、`zstd:chunked` | 参考可验证索引和远程定位 | eStargz 的 `VerifyTOC` 核对整份 JSON TOC 并返回块验证器，`ChunkEntryForOffset` 可定位文件分块，`innerOffset` 允许多文件共用 gzip 流。`zstd:chunked` 的 Rust 库能读 footer 定位信息、解析 manifest/tarsplit 并枚举内容引用。两者适合参考外部可信摘要如何绑定有偏移的内容索引。OFPD 的小页按需验证、固定逻辑块和 Pages 路径语义仍由自身格式定义。 [eStargz 格式](https://github.com/containerd/stargz-snapshotter/blob/main/docs/estargz.md) · [eStargz Go API](https://pkg.go.dev/github.com/containerd/stargz-snapshotter/estargz#Reader.VerifyTOC) · [`zstd:chunked` 格式](https://github.com/containers/zstd-chunked-rs/blob/main/docs/format.md) · [Rust 读取接口](https://github.com/containers/zstd-chunked-rs/blob/main/src/lib.rs) |
| SquashFS、`backhand` | 可做归档布局对照原型 | SquashFS fragment 能合并小文件或文件尾部。`backhand` 的 v4 文件读取器实现 `Read` 与 `Seek`，适合测本地随机读取和打包效率。v4 文件系统读取器提供内存目录树，直接套用还需要另建可信分页和远程区间适配。 [Linux SquashFS](https://docs.kernel.org/filesystems/squashfs.html) · [Backhand v4](https://docs.rs/backhand/latest/backhand/v4/filesystem/reader/index.html) · [Backhand 随机读](https://docs.rs/backhand/latest/backhand/v4/filesystem/reader/type.SquashfsReadFile.html) |
| Zstandard Seekable、EROFS、Nydus RAFS | 参考帧表、块映射和按块验真 | Zstandard Seekable 的帧表用于定位，帧校验是可选的截断 xxHash64。EROFS 的 chunk-based layout 可借鉴固定大小、独立寻址的块。Nydus 支持 bootstrap、数据 blob、延迟读取和块摘要，能对照索引与数据的分离方式。引入完整只读文件系统和它的元数据、挂载或存储语义，仍需适配 OFPD 的 HTTP 路径与 OFC 的槽位配额。 [Seekable 规范](https://github.com/meta/zstd/blob/dev/contrib/seekable_format/zstd_seekable_compression_format.md) · [EROFS 磁盘格式](https://erofs.docs.kernel.org/en/latest/ondisk/index.html) · [Nydus 设计](https://github.com/dragonflyoss/nydus/blob/master/docs/nydus-design.md) |

### 区间读取与校验

- **权威源按后端声明能力。** 当前 `objectstore.Backend.Get` 只暴露 `io.ReadCloser`。本地后端已有 `*os.File`，可用 `io.NewSectionReader` 按偏移读取。当前 S3 `Get` 未传 `Range`，配置 CDN 时还会改走只接受 `200` 的 HTTP 读取器，WebDAV 使用 `Stat` 和 `ReadStream`。为 OFPD 在存储层增加显式的区间读能力，S3、R2、OSS 以各自的 `GetObject` 区间请求接入，MinIO、CDN 和 WebDAV 按实际端点验收。缺少可用随机读的后端，可由授权资源节点先准备同一版本的完整副本。 [对象存储接口](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/infra/objectstore/storage.go#L28) · [本地存储](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/infra/objectstore/local.go#L57) · [S3 分支](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/infra/objectstore/s3.go#L74) · [CDN 分支](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/infra/objectstore/http.go#L16) · [WebDAV 分支](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/infra/objectstore/webdav.go#L70) · [Go `NewSectionReader`](https://pkg.go.dev/io#NewSectionReader) · [S3](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html) · [R2](https://developers.cloudflare.com/r2/api/s3/api/) · [OSS](https://www.alibabacloud.com/help/en/oss/developer-reference/getobject)
- **内部区间绑定不可变编码字节。** HTTP 请求使用 `Accept-Encoding: identity`，要求 `206`、精确的 `Content-Range`、描述中固定的包总长，以及精确的响应体长度。按已知的源站强验证器做条件读取，摘要校验仍以可信发布描述为准。意外 `200`、编码变换、截断或超长都切备，整包读取只由显式整包任务发起。相邻帧合并为一个连续区间即可兼容 S3 的单区间接口，逐帧验证后立即交付。 [HTTP Range 与 Content-Range](https://www.rfc-editor.org/rfc/rfc9110.html#section-14) · [S3 Range](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html)
- **索引自身有硬上限。** 发布描述绑定部署、包长、逻辑块大小和根索引位置及 SHA-256，根索引逐级绑定路径页与块表页。规定根目录和每页的最大字节数、条目数及索引深度，用多级目录支持大包。读取端先核对索引页长度和摘要，再解析偏移、长度及路径，检查溢出、越界和无效映射。部署授权及块成员关系在本地查块或访问同区节点前完成。 [现有配置同步校验](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/edge/src/control/config_sync.rs#L20-L51) · [OFPD 格式](./ofpd-ofc-design.md#ofpd-部署文件)
- **解码上限由读取端执行。** v1 raw 块的编码长度等于解码长度。Zstd 块只接受一帧和预期的编码长度，流式解码用 `window_log_max` 限制窗口，输出使用预先定长的缓冲区，核对精确解码长度和 SHA-256。单次 `bulk::Decompressor::decompress_to_buffer` 也可写入定长缓冲，但 `ZSTD_d_windowLogMax` 只限制流式解码，使用 bulk 路径时需单独校验帧头所声明的窗口。多个小文件共块时，摘要覆盖完整解码块，含格式规定的零填充。 [Zstandard 帧规范](https://www.rfc-editor.org/rfc/rfc8878.html#name-frames) · [Rust 批量解码源码](https://github.com/gyscos/zstd-rs/blob/5c4970b9ca1735b1bb19008729d5f4538fbdbc23/src/bulk/decompressor.rs#L80-L108) · [Zstandard 窗口参数](https://github.com/meta/zstd/blob/v1.5.7/lib/zstd.h#L637-L647)

## OFC 缓存与配额

OFC 使用连续分段文件，磁盘层以按字节计费的分段 LRU 起测。应用热层复用 TinyUFO，与仅使用内核页缓存的配置对照。Rust 复用标准偏移 I/O、字节信号量和同卷原子发布模式。OFC 管理槽位、代次、读者引用、命名空间计费及写入预留。 [OFC 冷热分层](./edge-artifact-cache-framework.md#冷热分层与置换) · [Rust `FileExt`](https://doc.rust-lang.org/std/os/unix/fs/trait.FileExt.html) · [Edge 队列字节预留](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/edge/src/telemetry/access_log.rs#L117-L147) · [Edge 原子发布](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/edge/src/config.rs#L545)

| 方案 | 用法 | 与 OFC 的关系 |
| --- | --- | --- |
| Rust `FileExt`、Tokio `Semaphore` | 直接复用 | 用 `read_exact_at`、`write_all_at` 对块槽做完整的偏移读写，段文件不用 append 模式。用受限阻塞任务执行磁盘 I/O 和较重的校验或解码，任务持有并发许可直到实际结束。`spawn_blocking` 已启动的任务不会因调用方取消而中止。 [Rust `FileExt`](https://doc.rust-lang.org/std/os/unix/fs/trait.FileExt.html) · [Tokio `spawn_blocking`](https://docs.rs/tokio/latest/tokio/task/fn.spawn_blocking.html) · [Tokio `Semaphore`](https://docs.rs/tokio/latest/tokio/sync/struct.Semaphore.html) |
| Linux 页缓存、TinyUFO | 直接复用本机热层 | 缓冲偏移读利用内核页缓存。TinyUFO 用于热点索引、块或小对象，容量用权重估算；另外按实际字节计算发出后仍被读者持有的缓冲。 [Linux Multi-Gen LRU](https://kernel.org/doc/html/v6.15/mm/multigen_lru.html) · [TinyUFO 0.9.1](https://docs.rs/crate/TinyUFO/0.9.1/source/) |
| Pingap `FileCache` | HTTP 基线及回退后端 | 当前锁定版本先查 TinyUFO 热层，再用 `fs::read` 读取对象文件。写入汇集完整响应体，暂存并 `rename` 后按文件长度记账。对照 OFC 按块交付与写入预留的收益。 [Pingap 容量估算与淘汰](https://github.com/vicanso/pingap/blob/a2c7975b1573afc8480efae58167bd0a362ed53c/pingap-cache/src/file.rs#L438-L550) · [Pingap 磁盘读写](https://github.com/vicanso/pingap/blob/a2c7975b1573afc8480efae58167bd0a362ed53c/pingap-cache/src/file.rs#L692-L846) · [Pingap 响应填充](https://github.com/vicanso/pingap/blob/a2c7975b1573afc8480efae58167bd0a362ed53c/pingap-cache/src/http_cache.rs#L429-L466) |
| CacheLib HybridCache | 参考冷热迁移和控制写入 | 参考内存与磁盘统一的对象生命周期、磁盘写入准入、热点重插及冷段回收。OFC 的两个本地层按各自预算准入，L1 淘汰不触发前台磁盘写入。 [混合缓存](https://cachelib.org/docs/Cache_Library_User_Guides/HybridCache/) · [磁盘配置](https://cachelib.org/docs/Cache_Library_User_Guides/Configure_HybridCache/) |
| Foyer | 可做磁盘缓存对照原型 | `FsDeviceBuilder::with_capacity` 可设置设备容量，构建时会按对齐调整。块引擎按回收块淘汰变长、4 KiB 对齐的记录，有独立刷写缓冲和提交队列。可比较其恢复速度与命中率，设备配置值需和实际分配、刷写内存、暂存占用分开核对。按内容固定长度扣费、跨产物统一预留及固定读引用仍需由 OpenFlare 管理。 [Foyer 设备容量](https://docs.rs/foyer/0.22.6/foyer/struct.FsDeviceBuilder.html#method.with_capacity) · [Foyer 块引擎](https://docs.rs/foyer/latest/foyer/struct.BlockEngineConfig.html) |
| `quick_cache`、Moka | 可做进程内索引页或热块对照原型 | `quick_cache` 有按权重容量、分片和 `get_value_or_guard_async`，置换策略基于修改后的 Clock-PRO。Moka 有 `weigher` 和 `try_get_with`，容量约束按其文档是 best effort。两者的权重只衡量所配置的缓存项。严格内存上限仍需计入在途解码、索引结构、发送中仍持有的缓冲及 Linux 页缓存。先以 Linux 页缓存和仓库中已锁定的 TinyUFO 为基线，再看通用内存库是否带来收益。 [quick_cache](https://docs.rs/quick_cache/latest/quick_cache/) · [quick_cache 并发接口](https://docs.rs/quick_cache/latest/quick_cache/sync/struct.Cache.html) · [Moka](https://docs.rs/moka/latest/moka/future/struct.Cache.html) · [Linux cgroup v2 内存记账](https://docs.kernel.org/admin-guide/cgroup-v2.html#memory-interface-files) |

Pingora 0.9.1 的 `Storage` 支持独立的命中读、缺件写、元数据更新和精确失效。OFC 在该接口下接管存储，无需修改上游 Pingora。先用现有请求过滤、`CacheLock` 和站点配置跑通完整响应的按块读写，再验证失效和区域复用。 [Pingora 锁定接口](https://github.com/cloudflare/pingora/blob/f86ffda5d3ae5c3baf5125682138b33b26c01b08/pingora-cache/src/storage.rs#L144-L252) · [存储适配及切换](./edge-cache-design.md#4-ofc-存储后端设计)

### 硬配额与恢复

1. **写入先预留。** 一个节点对缓存卷使用单一配额账本，统一覆盖 OFC 段、索引、完整 OFPD、暂存文件及在途分配。复用已分配槽位只消耗一个逻辑槽，扩段时按文件系统分配粒度预留增量并检查 `statvfs` 的可用块和 inode 水位。Linux 支持时用 `fallocate` 在发布新段前确认分配，使用 `st_blocks` 核对实际分配。`statvfs` 是全卷采样，共用卷如需由内核执行上限，可在支持的文件系统上配置项目硬配额。进程升级交接时，上一进程交还缓存卷所有权后，新进程再接管可变段和账本。 [Linux `fallocate`](https://man7.org/linux/man-pages/man2/fallocate.2.html) · [`stat` 分配块](https://man7.org/linux/man-pages/man3/stat.3type.html) · [`statvfs`](https://man7.org/linux/man-pages/man3/statvfs.3.html) · [XFS 项目硬配额](https://man7.org/linux/man-pages/man8/xfs_quota.8.html)
2. **先退役，再回收。** 段或槽从索引退役后，等持有该代次的读者完成偏移读取再覆写或关闭。槽回收到空闲表只释放逻辑容量。删除段后，最后一个文件描述符关闭才可释放磁盘用量。首版 OFC 重启后冷启动，后续再按收益评估带校验的槽表检查点。完整包缓存经复验后可恢复。需要承诺持久化的完整副本或发布指针沿用同卷暂存、文件同步、原子 `rename` 和目录同步。 [Linux `unlink`](https://man7.org/linux/man-pages/man2/unlink.2.html) · [`rename`](https://man7.org/linux/man-pages/man2/rename.2.html) · [`fsync`](https://man7.org/linux/man-pages/man2/fsync.2.html)
3. **512 MiB 节点先跑零缓存。** 首轮关闭制品磁盘缓存及进程内热块，用有界索引页、并发和传输缓冲服务冷读。数据缓冲按实际持有的字节计费，直到最后一个共享读者释放。约束请求等待者数、在途回源、解码上下文与响应发送缓冲，观察 `memory.current`、`memory.peak`、`memory.stat` 的 `anon`/`file` 和 `memory.events`。打开 OFC 或热块后再回放相同压力，区分应用热块与内核页缓存耗用。 [Linux cgroup v2 内存接口](https://docs.kernel.org/admin-guide/cgroup-v2.html#memory-interface-files)

### 首轮验证

- 用同一批真实 Pages 归档对比 `16 / 64 / 256 KiB` 逻辑块，以 `64 KiB` 作为拟定起点。在相同布局下比较 raw 与 Zstd，分别衡量小文件冷读、长文件顺序读取和局部 Range 的索引字节、数据放大、解码耗时、相邻版本的块复用率及 p95/p99 首字节延迟。记录每种布局的构建空间峰值和完整包大小。
- 用 `1 vCPU / 512 MiB` Linux Edge 跑零缓存、OFC 磁盘缓存和少量热块三个配置。回放热点、一次性扫描、慢客户端、并发冷读和后台整包下载，核对物理峰值、队列内存、缓存命中率与对现有代理流量的影响。64 MiB 段和每次读取 4～16 块属于试验值。
- 检查跨语言编解码、索引越界、意外 `200`、错误 `Content-Range`、截断、写盘 `ENOSPC`、重启后 OFC 冷启动、旧代次并发读、缩容时打开的已删除段。通过条件包括有效字节先验证后发送、分配可计费、写缓存失败时有界直通，以及重启后完整包复验通过才可读取。

## 计算运行时和任务调度

| 依赖或方案 | 选择 | 复用范围 |
| --- | --- | --- |
| `wasmtime`、`wasmtime-wasi`、`wasmtime-wasi-http` | **直接用于可选执行器** | 复用 Component 编译、加载、实例和 WASI HTTP P2 宿主。固定受支持的发行线和目标平台。OpenFlare 实现部署授权、导入清单、出站策略及请求准入。默认 Edge 制品的构建保持独立。 [Wasmtime P2](https://docs.wasmtime.dev/api/wasmtime_wasi_http/p2/index.html) · [平台支持](https://docs.wasmtime.dev/stability-platform-support.html) |
| `wasm-tools` | **直接用于 CI 和产物检查** | `validate` 验证组件结构，`component wit` 检查导入导出。与执行器实际链接、导入白名单和就绪探测配合。无需在每个 Edge 安装开发工具。 [wasm-tools](https://github.com/bytecodealliance/wasm-tools#included-tools) |
| Tokio、Wasmtime `StoreLimits`、cgroup | **直接用于执行资源控制** | Tokio 管理有界队列和运行许可，`StoreLimits` 管理 Store 内的资源，cgroup 管理进程总量。`memory_size` 约束每个线性内存。Epoch 或 fuel 约束活跃的 Wasm，宿主 I/O 和请求发送另行遵守期限与取消。 [StoreLimits](https://docs.wasmtime.dev/api/wasmtime/struct.StoreLimitsBuilder.html) · [阻塞宿主调用](https://docs.wasmtime.dev/api/wasmtime/struct.Config.html#interaction-with-blocking-host-calls) · [Linux cgroup](https://docs.kernel.org/admin-guide/cgroup-v2.html) |
| `sysinfo`、系统控制组、CoreMark | **复用节点采集，先验证跑分件** | 仓库已有 `sysinfo` 主机数据及部分 cgroup 内存读取。结合进程亲和性、父组 CPU 上限和工作卷实际余量做资格判断。复用 CoreMark 上游源码和校验用例作为 Wasm 跑分工作负载，同一执行配置才比较得分。 [现有性能配置](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/edge/src/runtime/performance.rs#L224) · [CoreMark](https://github.com/eembc/coremark#run-rules) |
| Kubernetes Scheduler | **参考 Filter、Score、Reserve** | 在现有 Go 业务域中过滤和排序，事务预留容量，执行器再做本地准入。准备失败或租约到期释放预留。当前部署沿用 OpenFlare 控制面。 [Kubernetes 调度框架](https://kubernetes.io/docs/concepts/scheduling-eviction/scheduling-framework/) |
| Asynq、现有任务执行器 | **直接复用调度、任务重试和状态查询** | 按至少一次投递处理。`Unique` 或 `TaskID` 管理重复入队，当前 OpenFlare 的手动重试也会生成新任务 ID。跨尝试幂等以业务调用 ID 为准，外部副作用由函数声明可重试条件。 [Asynq](https://github.com/hibiken/asynq) · [Unique Tasks](https://github.com/hibiken/asynq/wiki/Unique-Tasks) · [当前任务重试](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/internal/infra/task/executor.go#L179) |
| `workerd`、Spin | **保留兼容和开发用途** | 有实际 Workers 迁移需求时在专用节点验证 `workerd`。Spin 模板生成标准组件样例，部署和权限仍走 OpenFlare。运行时与托管产品的绑定、调度及隔离能力分别验收。 [workerd 部署与沙箱](https://github.com/cloudflare/workerd) · [Spin](https://github.com/spinframework/spin) |

初期在执行节点准备阶段编译原始 Wasm，并复用已编译组件。AOT 作为通过实测后采用的优化。`.cwasm` 属于可执行制品，反序列化只接受受信构建端签发、目标 CPU 和引擎兼容的字节。SHA-256 反映完整性，签发方身份独立核验。无编译器构建也要在实际系统沙箱下验证原生映射和升级回滚。默认关闭出站与未授权宿主导入，`WasiHttpHooks` 可用于对显式开放的 HTTP 绑定实施授权。 [Wasmtime 预编译](https://docs.wasmtime.dev/examples-pre-compiling-wasm.html) · [`Component::deserialize` 安全边界](https://docs.wasmtime.dev/api/wasmtime/component/struct.Component.html#method.deserialize) · [HTTP 宿主挂钩](https://docs.wasmtime.dev/api/wasmtime_wasi_http/trait.WasiHttpHooks.html)

## 内网计算的反向隧道与重试

| 依赖或算法 | 选择 | 复用范围 |
| --- | --- | --- |
| Pingora、`openflared`、Relay 和内置 rathole | **复用入口和网络拓扑** | 入口继续做站点匹配与防护，执行器沿用 Noise Attachment、就近中继和先建后断。网关前的 TLS 终止复用现有反向代理，Gateway 依据 `tunnel_id` 应用主控下发并确认的策略。 [现有 Tunnel](./tunnel-design.md) · [计算隧道设计](./edge-compute-placement-design.md#复用-tunnel-的边界) |
| 已锁定 `reqwest` 0.12.28 | **复用 HTTP 客户端与连接池** | 计算调用客户端用 `retry::never()` 并禁止重定向。内网 TLS 验证对端身份。 [reqwest 客户端](https://docs.rs/reqwest/0.12.28/reqwest/struct.ClientBuilder.html#method.retry) · [禁用重试](https://docs.rs/reqwest/0.12.28/reqwest/retry/fn.never.html) |
| Relay 与 Connector 已有 Hyper、`http-body-util`、`bytes` | **复用转发和缓冲限额** | `Limited` 限单个请求体，有界信号量限制同时持有的缓冲，`Bytes` 支持持有同一缓冲。分别约束 Relay 和 Connector 的读取与发送。大输入走授权产物引用。 [有界 Body](https://docs.rs/http-body-util/0.1.3/http_body_util/struct.Limited.html) · [Relay 依赖](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/relay/Cargo.toml#L13-L22) · [Connector 依赖](https://github.com/Rain-kl/OpenFlare/blob/e024c7f0b97613dc20a37c19832a52f83b5dd9b0/tunnel/flared/Cargo.toml#L13-L26) |

内网调用按实际入口、Relay、执行器和请求尺寸归集样本。阶段耗时用于估算排序，交互时延目标用端到端 p95/p99 验收。内网主机重启时，新的执行进程取得新的实例 ID 和就绪租约，前一进程的租约无法证明新进程已加载该版本。部署表保存长期的调用关联，短期的执行状态按租约更新，路径质量由入口就地采样。计算隧道限制目录可见范围及入口权限。 [异构调度与内网节点](./edge-compute-placement-design.md)

## OFC 区域选源与取件

| 依赖或算法 | 选择 | 复用范围 |
| --- | --- | --- |
| HRW、Dijkstra、现有 Agent 目录 | **复用成员目录，增加授权连接图谱** | HRW 给出稳定副本候选，Dijkstra 在有界图谱上规划路径，实际命中由一次 `BatchRead` 确认。按完整路径成本选源，给权威源保留期限。 [HRW 原论文](https://www.eecs.umich.edu/techreports/cse/96/CSE-TR-316-96.pdf) · [缓存框架](./edge-artifact-cache-framework.md#定位包与查找块) |
| IPFS Bitswap、Dragonfly | **参考缺件查询和分发阶段** | Bitswap 的 `WANT_HAVE` / `DONT_HAVE` 可作协议语义参考。Dragonfly 可作为规模增长后的分发对照。复用已有成员目录，接收方按本机配额决定 Offer 是否接收。 [IPFS Bitswap](https://docs.ipfs.tech/concepts/bitswap/) · [Dragonfly](https://github.com/dragonflyoss/dragonfly) |

### 节点通信库选型

| 方案 | 采用条件 |
| --- | --- |
| **Quinn + Rustls + Tokio** | OFC 节点直连使用原生 QUIC 双向流。复用连接、认证、流控和拥塞控制，按 `BatchRead` 发送二进制块。Quinn 0.11.12 已在锁文件中，当前默认 Edge 依赖图未启用，接入时需显式声明。 [Quinn API](https://docs.rs/quinn/latest/quinn/struct.Connection.html) · [Edge 锁文件](https://github.com/Rain-kl/OpenFlare/blob/7f69b1759041e33b8fc6fd6bdab6446e9f0f9f48/edge/Cargo.lock#L2402-L2405) |
| **Pingora `HttpServerApp` + `reqwest` / Rustls** | 用现有客户端读取权威源 HTTPS Range。可用 Pingora 的流式服务端作为 QUIC 同批次性能对照。对照 HTTP/2 时需在客户端启用 `http2` 并验证实际 ALPN。 [Pingora 服务接口](https://github.com/cloudflare/pingora/blob/f86ffda5d3ae5c3baf5125682138b33b26c01b08/pingora-core/src/apps/mod.rs#L215-L237) · [reqwest features](https://docs.rs/crate/reqwest/0.12.28/features) |
| **`tonic` + Prost，Go 对端用 `grpc-go`** | 需要 Go/Rust 共享强类型契约时用于控制操作，或以服务端流作为性能对照。 [tonic](https://docs.rs/tonic/latest/tonic/) · [grpc-go](https://github.com/grpc/grpc-go) · [gRPC 传输](https://grpc.github.io/grpc/core/md_doc__p_r_o_t_o_c_o_l-_h_t_t_p2.html) |

在 `1 vCPU / 512 MiB` Edge 上，用相同连接复用、并发和批大小对照 QUIC 与 HTTP/2。回放单块、连续与离散的多块、整包和并发小读，记录首个可验证块和完传 p95/p99、CPU 时间、内存峰值及跨区字节。缺页对比只取必需块和同批预读，观察后续命中、未用预读字节及首块延迟。拓扑另按数百、上千节点回放冷启动、整组重连、机房失联和跨区拥塞，核对目录与探测开销、骨干负载和切路耗时。 [节点链路与查读](./edge-artifact-cache-framework.md#拓扑分区与同步)

## 建议实现顺序

1. **先验证两条最小链路。** Pages 做本地和对象存储的固定版本区间读，验证旧任务晚到及回滚。计算接一个指定节点，通过同一个 Gateway 验证 TLS、混合版本下的授权与映射、缓冲和切备。对照现有代理制品的体积与内存。
2. **验证 OFC 分层与 Pages 区域取件。** 用代表性归档决定 OFPD 分块和预读窗口，以 512 MiB 节点验证热层及磁盘边界。先验证 QUIC 批量读和图谱选路，再用跨区流量和前台 p95 决定整包预热额度。执行器在实际 amd64、arm64 节点验证 Wasmtime 和 CoreMark。
3. **接入 Pingora 本机存储。** 验证 HTTP 小记录、按块读写、代次更新和预算退化，再以同配置、同流量对照 Pingap，小范围切换存储后端。计算指定节点发布稳定后加入条件匹配与就绪续租。
4. **扩大区域共享。** 验证通用对象的版本化失效和失联退化，再开放获准的公开 HTTP 响应。按实际命中、冷启动和尾延迟选择扩散额度及磁盘索引恢复方案。
