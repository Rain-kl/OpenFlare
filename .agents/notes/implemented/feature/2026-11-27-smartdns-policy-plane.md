# Agent Note: SmartDNS 策略编译与权威解析数据面

Status: implemented

<!--
  后续演进：内嵌 Go 引擎与 Go 侧选点/求值已退役，见 [2026-12-25-retire-go-smartdns-engine.md](../simplification/2026-12-25-retire-go-smartdns-engine.md)。
-->

## Problem

SmartDNS 要同时满足三件事：策略用可视化流程图编排、Go 控制面与 Rust 权威解析器对同一份策略得出相同结果、以及解析器在 8 万 QPS 量级下仍能保持可用延迟。

最初这三件事分别实现：控制面自己求值一份，Rust 侧另写一份评分，两边靠人工对齐；可视化画布的受控节点由策略图重建，但 React Flow 的尺寸事件没有写回受控节点，节点内部没有稳定尺寸与端口数据，连线数量为零。

## Decision

### 单一编译产物

可视化图在 `internal/apps/openflare/smartdns/jdm.go` 编译成标准 `zen-engine` 的 `switchNode` + `expressionNode` 文档（`mode`、`weights.*`、`filters.*`、`max_answers`、`ttl`、`use_tag_weights`）。Go 的 `EvaluateJDM` 与 Rust `zen_engine` **消费完全相同的编译 JSON**，执行相同的四阶段评分：过滤 → `> 0.92` 过载剔除 → 5% 滞回 → 强制回退阶梯。编译结果同时作为两端的回归样例。

### 防腐边界

控制面 SmartDNS（`internal/apps/openflare/smartdns`）与 Rust `dns/`（`dns/src/quality.rs`）**从不直接查 `netquality` 或 `netintel` 内部表**。Go 侧经 `internal/apps/openflare/qualityapi` 适配器（`netquality/quality_provider.go`）取质量，由 `smartdns/imports_test.go` 机械守卫。

### Rust 侧异步隔离

`zen_engine::Decision::evaluate` 持有 `rquickjs` 的 `!Send` 内部状态（`Rc<RefCell<...>>`、`OnceCell<ValidatorCache>`），直接在 `handle_request` 里 await 会违反 `hickory_server::RequestHandler` 的 `Send` future 要求。

`dns/src/engine.rs` 的做法：请求/响应载荷转成纯 `Send` 的 `serde_json::Value`，经 `tokio::task::spawn_blocking` 进入线程本地的单线程 `tokio::runtime::Builder::new_current_thread()` 运行时执行 `decision.evaluate(...)`。**只在 L1 缓存未命中时执行**。

### 性能

初次基准 `ratio = 0.349`（4,575 vs 13,102 QPS），三个原因：默认 `hickory_server=info` 每包打两行日志（约 161k 行 stdout）、5 秒 L1 缓存上限在基准中途过期、每包堆分配（`format!` / `.to_string()` / `is_authoritative_query` 字符串分配）与单互斥 `Histogram` 争用。

修复：默认 tracing 过滤为 `info,hickory_server=warn`；引入零分配 `ClientPrefixKey`（`/24` v4、`/48` v6 位掩码枚举）、结构化 `AnswerCacheKey`、提前 RRL 检查、`ArcSwap::load()` 守卫、在字符串规范化之前先查 L1、`dns/src/metrics.rs` 用 16 分片 `try_lock` 直方图。release 基准（`queries=40000, concurrency=32`，64 个不同 `/24` ECS 前缀）达到 `ratio = 0.871`（80,931 QPS vs bare hickory 92,904），目标为 ≥ 70%。

`components/dns/src/snapshot.rs` 将 L1 绑定到每个 `CompiledSnapshot`。主控进程重启后版本号会从 1 重新计数，单靠版本号区分缓存可能让新策略读到旧应答。对端限流和 ECS 应答构造保留在查缓存之前，缓存只存通过权威范围和策略检查的记录。未命中时仅把允许缓存的查询计入命中率分母。切换快照后需要重新预热，在途请求仍持有旧快照及其缓存。

验证时运行 `cargo test --locked --manifest-path components/dns/Cargo.toml`，其中 UDP 测试覆盖同版本替换快照、精确地址和时段条件。CI 用 `bench --queries 3000 --concurrency 4 --rounds 7` 交替测量两个服务，按每轮比值的中位数判断是否达到 0.70。单轮 1,000 次请求只需数十毫秒，短暂的调度延迟就能改变判定。固定轮数会增加压测耗时，但所有轮次都参与判定，任何一轮收包超时都会失败。

### 分支与标签

流程图保存结构化条件，控制面编译到既有 JDM。`smartdns_request` 携带时区、匹配参数、客户端前缀范围与节点池。分支主备池共享既有评分算法但独立约束候选范围：主池先选，备用池接管整份应答，**避免混合池 TTL**；启用过载切换时按单项容量利用率剔除节点。已有无分支限制的策略继续使用历史回退。

编辑器与节点快照通过标签 ID 对齐新选择，继续用 DNS 快照的字符串字段；主选、过载备用、静态备用与最后一级回退共用标签范围；没有匹配标签的 Edge 时返回空应答。

精确 IP/CIDR 与时段规则**跳过前缀 L1 应答缓存**；ECS 地址位不足时只匹配可由已提供前缀确定的规则；空的分支应答以零 SOA TTL 减少递归解析器上的跨区域负缓存。

### 可视化编辑

编辑器在单独的静态兼容路由读取策略。React Flow 的测量、拖拽过程与选中状态在画布内维护，拖动完成后再把位置写回策略图；条件节点按分支渲染独立端口，增删排序分支后重新测量；删除分支或节点时同步移除对应连线。可视化图与原始 JDM JSON 分别由明确的策略模式提交，查看编译结果时保存来源仍为可视化图。画布删除键只在画布拥有焦点时处理，拖放坐标通过当前视口转换。

### Cloudflare 委派

强制使用非代理 CNAME 指向，使递归解析器把客户端 ECS/源 IP 直接交给 OpenFlare SmartDNS 权威 NS，不被 Cloudflare 代理 IP 掩盖。

### 交付

`openflare-dns` 与 `openflare-edge` 对齐：`OPENFLARE_DNS_VERSION` 编译期注入并同时写入 `--version`、`/metrics` 与 `ready.json`；`--token-file` / `--token-type`（`discovery` | `instance`）避免命令行暴露令牌；`<cache_dir>/identity.json`（原子 `0600`）在重启后保留 `instance_id` / `instance_token` / `listen_addr` / `public_addr`，支持 `X-DNS-Token` 恢复会话、失效时回退 bootstrap token 重注册；监听就绪后写 `ready.json`（含 `pid`、`binary_version`、`listen`、`updated_at`），退出时由 `ReadyFileGuard` 清理，同时监听 `SIGINT` 与 `SIGTERM`。

非 root 绑 53 端口：systemd 用 `AmbientCapabilities=CAP_NET_BIND_SERVICE`，Alpine 镜像（UID/GID 10001）用 `setcap cap_net_bind_service+ep`；容器默认监听 5353，由宿主机按 `${OPENFLARE_DNS_PORT:-53}:5353/udp|tcp` 映射。发布走 `dns-vX.Y.Z` 正式版与 `canary` 预发布两条线，`make_latest: "false"` 避免覆盖主服务端 Release。

## Alternatives considered

**Go 与 Rust 各写一套评分**。实现自由，但两端必然漂移，且漂移只在真实流量下暴露；共享编译 JSON + 两端回归样例是唯一能保证一致的做法。

**在 Rust 里直接同步调 `zen_engine`**。会违反 `Send` 约束导致编译不过；`spawn_blocking` + 线程本地 current_thread runtime 是代价最小的隔离方式，代价是只在线程池上执行（因此必须放在 L1 未命中路径）。

**把质量查询直接放进 SmartDNS 模块**。少一层适配器，但会把 `netquality` 的表结构与预测实现变成 SmartDNS 的隐式依赖，任何质量侧重构都会击穿解析器；防腐边界是可机械守卫的。

**放宽 L1 缓存上限以提升基准分数**。会掩盖每包分配的真实成本；先做零分配键与分片直方图，再让缓存按真实 TTL 过期，才能得到可信的 87.1%。

## Consequences

收益：同一份策略在控制面模拟器与 Rust 解析器上结果一致；解析器在 32 并发、4 万查询下达到 bare hickory 的 87.1%；分支主备池不会混用 TTL；Cloudflare 委派不会掩盖客户端真实地址。

代价：`spawn_blocking` 让策略求值只能在线程池上跑，策略复杂度直接影响线程池占用；可视化图与 JDM 两套提交模式需要用户理解"保存来源"；`identity.json` 与 bootstrap token 的两级恢复逻辑让"令牌失效"有两条路径。

已知边界：`rquickjs-sys 0.10.0` 已含 `x86_64` / `aarch64-unknown-linux-musl` 预编译绑定，无需 `bindgen`；基准数据来自单机 release 构建，真实递归解析器分布与 Anycast 下的表现需线上验证。
