# OpenFlare Edge 架构设计

OpenFlare Edge（`openflare-edge`）是基于 Pingora 构建的边缘代理与安全网关，负责统一承载 HTTP/HTTPS 反向代理、TLS 终止、WAF 流编排与 OWASP CRS 检测、PoW 人机验证、站点认证、请求限流、TinyUFO 响应缓存、Pages 静态托管及原生网络质量观测。控制面通过版本化清单协议（`config_sync v1`）向边缘节点分发配置，节点校验后在内存中完成原子切换，无需重载进程或中断现有连接。

---

## 1. 双进程模型与守护容灾

`openflare-edge` 在单个二进制内采用控制面监督线程与 Pingora 数据面协同运行的双进程架构（`components/edge/src/main.rs`、`components/edge/src/control/`、`components/edge/src/proxy/`）：

```text
systemd (Type=notify, Restart=always, RestartSec=5)
  └─ openflare-edge supervisor（控制面）
       ├─ 心跳 / WebSocket 长连接、配置与资源同步、TLS 内存私钥拉取
       ├─ 公网 IP 探测、Pages 包拉取与原子解压、访问日志 spool 投递
       ├─ 每 1s 探测监听器存活状态并输出 ready.json
       ├─ 隔离探测子进程：openflare-edge probe-worker（按需启用 CAP_NET_RAW）
       └─ Pingora 数据面工作进程
            ├─ HTTP / HTTPS (SNI + ALPN HTTP/2) 监听器（2s 优雅排空窗口）
            ├─ WAF / PoW / Auth / RateLimit / EdgeCache / Origin Error Page
            └─ 直连反代、tunnel-routing.v1 L7 穿透网关转发、Pages 本地服务
```

* **控制循环互斥与就绪通知**：控制面通过 `$STATE_DIR/control.lock` 的文件锁（`flock`）确保同一状态目录同时仅存在一个活跃控制环路；当 HTTP 与 TLS 监听器全部进入监听状态后，写入 `$STATE_DIR/ready.json`（包含 `pid` 与 `binary_version`），同时作为 systemd `Type=notify` 与 Docker `HEALTHCHECK` 的就绪凭据。
* **存活恢复与无缝重载**：控制面持续检测数据面存活与监听状态，数据面异常退出时自动重新拉起；控制面进程异常退出时由 systemd 以 5 秒间隔自动重启。收到线程数或监听器等启动期变更时，Pingora 数据面以 2 秒连接排空宽限期（`grace_period_seconds = 2`）优雅退出，并在非自更新切换场景下通过 `exec()`（剥离 `--upgrade` 参数）重新绑定监听套接字，确保新套接字选项生效。
* **可选离线 HTTPS**：配置状态目录之外独立提供的 32 字节密钥后，Edge 以 AES-256-GCM 保存通过认证的 TLS 私钥。默认授权 3600 秒，节点可配置；授权未过期且证书有效时，即使控制端不可用也能冷启动 HTTPS。未启用时保留仅内存私钥，冷启动仍需控制端重新下发。

* **本地快照与冷启动恢复**：节点运行期将已校验快照持久化至 `$STATE_DIR/snapshot.json`（及上一健康版本 `snapshot.previous.json`）。控制面失联期间，运行中节点继续沿用内存路由与私钥提供服务；若节点在控制面不可达时冷启动，HTTP 路由与静态策略可从本地快照立即恢复，待控制面恢复连通后再按需拉取 HTTPS 私钥恢复 TLS 握手，无需重启进程。

---

## 2. 进程加固与最小权限模型

* **Linux 内核与进程级加固**：`components/edge/src/main.rs` 启动执行体在 Linux 平台调用 `prctl(PR_SET_DUMPABLE, 0)` 与 `setrlimit(RLIMIT_CORE, 0)`，禁止调试附加（`ptrace`）与核心转储文件生成，阻断从内存转储提取敏感凭据。
* **systemd 服务沙箱（`scripts/install-openflare-edge.sh`）**：安装脚本创建专用非特权系统账号 `openflare-edge` 运行服务，仅授予低端口绑定能力 `CAP_NET_BIND_SERVICE` 与主动探测所需的 `CAP_NET_RAW`（仅限隔离的 `probe-worker` 子进程使用），并强制启用 `NoNewPrivileges=true`、`PrivateTmp=true`、`ProtectSystem=strict`、`ProtectHome=true`、`ProtectKernelTunables=true`、`ProtectKernelModules=true`、`ProtectControlGroups=true`、`RestrictSUIDSGID=true`、`LockPersonality=true`、`MemoryDenyWriteExecute=true`、`RestrictNamespaces=true`、`SystemCallFilter=@system-service`、`LimitCORE=0` 与 `UMask=0077`。
* **状态目录最小读写面**：状态目录 `/var/lib/openflare-edge` 收紧为 `0750` 属主 `openflare-edge:openflare-edge`，作为运行时唯一可写路径存放 `identity.json`（`0600`）、`snapshot.json`（`0600`）、`performance-policy.json`（`0600`）、`tunnel-routing.json`（`0600`）、GeoIP 数据库、Pages 发布目录及 `access-logs.jsonl` 缓冲文件。
* **静态 musl 容器镜像（`docker/Dockerfile.edge`）**：基于 Alpine 构建零动态库依赖的静态可执行文件，默认以非 root 用户 `10001:10001` 运行，仅对可执行文件授予 `cap_net_raw+p` 文件能力；配合容器运行时 `--cap-add=NET_RAW` 后，仅主动探测子进程按需提权，代理主线程始终保持最小权限。

---

## 3. TLS 私钥与紧急隔离

自配置契约 v4（`CONTRACT_VERSION = 4`，声明能力 `shared-snapshot-v1`、`tls-sni-h2-v1`、`policy-runtime-v1`、`tls-memory-keys-v1`）起，OpenFlare Edge **默认**不在边缘磁盘保存 TLS 私钥；只有明确配置独立离线密钥后，才可加密保存限时授权的密钥快照：

1. **快照脱敏落盘**：控制面下发配置快照及节点本地持久化 `snapshot.json` 仅保留证书公钥链（`cert_pem`）与 SHA-256 指纹（`cert_sha256`），不包含 `key_pem`。
2. **内存密钥环与 `zeroize` 擦除**：节点通过 `POST /api/v1/agent/tls/keys`（响应禁用 HTTP 缓存）按活跃发布范围拉取私钥，解析并存入内存容器 `CertificateKeyRing`（按 `(cert_id, cert_sha256)` 索引）。临时 PEM 缓冲包裹于 `zeroize::Zeroizing<String>`，解析完成后自动归零；每次快照切换调用 `retain_for()` 清理已下线或已轮换的旧密钥。
3. **可选加密离线密钥**：离线密钥参数指向状态目录之外单独管理的 32 字节原始密钥文件，不得向组和其他用户开放读取。节点使用 0700 目录、0600 密文文件，绑定节点/控制端、快照版本与摘要、证书标识与摘要。授权有效期不超过最后一次认证时刻加配置时长及证书有效期，重启不能延长；缩短本地时长立即生效，增大时长需要控制端重新认证。TLS 新握手禁用会话恢复，并在每次新 HTTPS 请求检查有效期。紧急隔离和明确的凭证撤销响应会清除内存密钥、写入撤销标记并尝试移除密文文件。

   **安全边界**：离线节点无法立即接收证书撤销。没有可信单调时钟/硬件存储时，重启后的系统时间与持久化数据同时回滚无法可靠识别；磁盘只读或耗尽导致撤销标记和删除失败时，也无法保证重启后的撤销状态。已建立的流不会在离线期限到达时强制中止。建议使用独立只读凭证挂载，怀疑失陷时从独立凭证源吊销密钥。
4. **证书下发审计与紧急隔离（`of_node_cert_deliveries`）**：控制面记录每台节点曾经在内存拉取过的证书公钥指纹、释放序号与下发次数。发现节点主机疑似失陷时，管理员可在控制台触发「紧急隔离」：
   * 节点模块保存隔离状态并轮换 `X-Agent-Token`，随后通知鉴权缓存清除旧凭据；
   * 通过 WebSocket 推送 `quarantined` 指令，节点调用 `CertificateKeyRing::clear()` 立即清零内存中的全部私钥；
   * 自动将绑定该节点的 DNS 指向分组切换至备用节点（`FailoverQuarantinedNode`）；
   * 按需自动轮换受影响范围内的 ACME 证书，并对旧证书发起 `CRLReasonKeyCompromise` 吊销。

---

## 4. 统一配置同步与局部故障隔离

节点通过周期心跳 `POST /api/v1/agent/nodes/heartbeat` 与控制面同步配置清单，并在连接 WebSocket 后接收 `config_changed` 事件实时唤醒；启用 Redis 时唤醒事件跨控制面副本广播，断线重连后由心跳自动收敛。

| 资源键 | 数据内容 | 同步方式 |
| :--- | :--- | :--- |
| `performance.v1` | 当前节点的性能策略参数或默认配置 | 清单内联 JSON |
| `sites.v1` | 站点路由、证书公钥、WAF 编译图、响应页面与 Pages 引用 | 修订号 + SHA-256，按需拉取 |
| `pages-delivery.v1` | 生效快照引用的 Pages 项目目录 | 清单只带摘要，变更后异步拉取 |
| `tunnel-routing.v1` | L7 内网穿透隧道与同用户 Edge Mesh 接入节点 | 按摘要按需拉取 |
| `tunnel-ingress.v1` | 本节点的内网穿透接入配置 | 清单内联 JSON |
| `ofc-neighbors.v1` | 本节点的 Edge Mesh 邻居目录 | 清单内联 JSON |
| `ofc-graph.v1` | 量化后的 Edge Mesh 链路图 | 清单内联 JSON |
| `compute.v1` | 分配给本节点的 Compute 部署与调用路径 | 清单内联 JSON |
| `waf.ip-group.v1/<id>` | 生效快照引用的 WAF IP 组规则集 | 小对象内联，大对象按需拉取 |

资源提供者在 `internal/apps/openflare/agent/config_sync.go` 统一注册，内联限制为单资源 `32 KiB`、单份清单 `64 KiB`。节点统一调用 `GET /api/v1/agent/config/pull?key=<资源键>&sha256=<摘要>` 拉取远端资源（若控制端资源已变更则返回 HTTP `409` 触发重读），忽略未知资源键。

* **同一份清单共用一次发布标识**：`sites.v1`、`pages-delivery.v1` 与 `waf.ip-group.v1/<id>` 在同一次清单生成中共用一次「当前 Pingora 发布」的读取，保证三者描述同一份发布；单资源拉取不继承该结果，始终按拉取时刻生效的发布校验摘要。
* **IP 组编码按源数据复用**：WAF IP 组只有在源数据（含成员顺序）完全一致时才复用上一次的编码结果，省去重复序列化与校验和计算；需要驻留的源数据总量超过 `20 MiB` 时（被禁用组仍保留原始成员列表）不再缓存，仅返回本次结果。

* **状态对账与局部回退**：心跳同时上报 `latest_config_version` 与 `current_version`。候选快照在摘要、结构和证书校验后原子切换。Pages 归档由独立后台循环准备，继续使用该项目最后一次已就绪的版本。若快照校验或不可重试的应用错误发生，节点保持最后一份健康快照，并在后续心跳跳过同一失败修订的重拉，直至新修订发布、节点重启或控制端触发强制同步。磁盘空间或配额不足属于暂时故障，不会阻止该修订在后续心跳自动重试。 普通启动时若已恢复快照但无法写入就绪文件，代理继续运行并重试保存；保存成功前不发送 systemd 就绪通知。服务管理器的启动超时及试运行升级的确认规则保持不变。

---

## 5. 性能策略、HTTP 响应缓存与自更新

### 5.1 运行时性能策略

每个节点可显式绑定一条性能策略（未绑定时采用内置默认策略），持久化为 `$STATE_DIR/performance-policy.json`。

* **动态参数热更新**：回源超时、TLS 校验与 ALPN 协议（`h1` / `h2h1` / `h2`）、部分缓存参数及连接池参数通过内存替换应用并隔离旧连接池；
* **启动期参数重载**：修改工作线程数（`threads` / `threads_auto`）、每监听描述符任务数（`listener_tasks_per_fd`）、`SO_REUSEPORT`、`TCP_FASTOPEN`、DSCP 或内存/磁盘缓存容量上限时，节点触发平滑重载并由 `exec()` 重新应用监听器与线程池参数。

### 5.2 基于 TinyUFO 的 HTTP 响应缓存

`components/edge/src/proxy/cache.rs` 通过共享引擎 `openflare-ofc`（`components/shared/ofc`）接入 TinyUFO 内存热层与分段磁盘存储：

* **OFC 存储**：HTTP 响应与 Pages 共享节点的数据块缓存，默认持久存储容量为 `500 MiB`，目录为 `$STATE_DIR/ofc`。HTTP 缓存保留站点规则和响应 TTL，默认对象上限为 `16 MiB`。 [性能策略](../guide/performance-policies.md#缓存存储设置)
* **缓存键隔离与隐私**：缓存主键由站点快照摘要、单对象大小上限、协议、Host 与完整请求 URI 哈希生成，确保存储文件名与写入日志仅保留不可逆散列 ID，不同快照或限额之间互不串扰。

### 5.3 访问日志缓冲与磁盘 Spool

访问明细的缓冲容量、刷写阈值、磁盘 spool 上限与心跳上报口径见[边缘可观测性与流量统计架构](./observability-design.md#21-采集与发送机制)。

### 5.4 公网 IP 探测与自更新通道

* **公网 IP 识别（`components/edge/src/control/node_ip.rs`）**：启动时及每 60 秒优先扫描本地网卡地址，过滤全部内网及保留 CIDR（`0.0.0.0/8`、`10.0.0.0/8`、`100.64.0.0/10`、`127.0.0.0/8`、`169.254.0.0/16`、`172.16.0.0/12`、`192.0.0.0/24`、`192.0.2.0/24`、`192.88.99.0/24`、`192.168.0.0/16`、`198.18.0.0/15`、`198.51.100.0/24`、`203.0.113.0/24`、`224.0.0.0/4`、`240.0.0.0/4` 及对应 IPv6 保留前缀）；网卡无公网地址时依次向 `https://api.ip.sb/ip`、`https://ip.me`、`https://api.ip2location.io/` 与控制端 `GET /api/geoip` 探测并校验公网可达性，全部不可达时回退上报 `0.0.0.0`。
* **三槽位安全自更新（`components/edge/src/control/update/`）**。受 systemd 托管（存在 `NOTIFY_SOCKET` 与 `INVOCATION_ID`）的非 root Linux 节点（`x86_64` / `aarch64`）可每 6 小时检查 GitHub `edge-v*` 发行版，也可按控制台指定的标签更新。下载包须通过 HTTPS 重定向白名单、大小限制（压缩包 128 MiB / 解压 256 MiB）、SHA-256 摘要校验、版本与协议探测（`config-sync-version` / `self-update-version`）。Linux 上的探测子进程通过 `/proc/self/exe` 启动，试运行文件提交后仍可执行定时延迟检测和主动网络探测。

状态目录中的 `edge-update.json` 原子记录最近一次升级的 ID、原版本、目标版本、阶段、起止时间、结果说明和上报状态。文件槽位只负责切换程序。

1. 下载、校验后将候选程序暂存到 `edge-update-next`。入口将它改名为 `edge-update-trial`，仅试运行一次。旧入口尚未写入升级记录时，候选进程从原 `ready.json` 补录来源版本。
2. 候选进程收到兼容的主控心跳、监听与配置就绪、写入 `ready.json` 并成功发送 systemd 就绪通知后，原子替换 `edge-update-active`。随后记录 `confirmed`，心跳才会报告 `edge_update_ready=true`。
3. 候选程序启动失败或超时后，入口改用上次活动程序，首次更新时使用安装入口本身。只有原版本重新就绪才记录 `rolled_back`。恢复再次中断或实际版本不符时记录 `recovery_failed`。启动期限由 systemd 单元控制，安装模板默认 90 秒。15 分钟是回滚或恢复失败后的重试冷却期。

---

## 6. 独立发布与版本注入架构

OpenFlare Edge 采用与 Server 及 DNS 解耦的独立发布线（`edge-v*`）：

* **编译期版本注入**：CI 工作流（`.github/workflows/build-release-openflare-edge.yml`、`publish-release-openflare-edge.yml`、`build-image-openflare-edge.yml`）通过环境变量 `OPENFLARE_EDGE_VERSION` 注入语义化版本（剥离 `edge-v` 前缀，例如标签 `edge-v0.1.6` 对应运行时版本 `0.1.6`，本地 `cargo build` 默认显示 `dev`），并在所有发布编译中使用 `cargo build --locked --release` 锁定依赖树。
* **多架构归档与镜像**：针对 Linux `amd64` 与 `arm64` 构建静态链接 musl 的归档包（含 `openflare-edge`、`VERSION`、`SHA256SUMS`、许可证与维护脚本）及 Alpine 运行时镜像 `ghcr.io/<owner>/openflare-edge`。向 `canary` 分支推送或手动调度 Canary 构建时，按下一修订号叠加工作流编号生成 `edge-v<X.Y.Z+1>-canary.<run_number>` 预发布标签；正式渠道与默认安装脚本仅筛选稳定版 `edge-vX.Y.Z`。

---

## 7. 代码模块结构

| 模块 | 职责 |
| :--- | :--- |
| `components/edge/src/main.rs`、`runtime/` | CLI 子命令（`run`、`probe-worker`、`config-sync-version`、`self-update-version`、`attack-rule-catalog`）、Linux 进程加固、监听就绪与性能/隧道路由状态管理 |
| `components/edge/src/protocol/` | 控制面快照契约解码（`CONTRACT_VERSION = 4`）与配置类型 |
| `components/edge/src/control/` | 节点注册与 `identity.json` 持久化、心跳、WebSocket 事件消费、`config_sync`、`node_ip` 探测与三槽位自更新 |
| `components/edge/src/config.rs` | 候选快照校验、本地冷恢复、`CertificateKeyRing` 全内存私钥管理与原子切换 |
| `components/edge/src/proxy/` | Pingora 监听与 2s 优雅退出、TLS SNI/ALPN、请求管线、直连与 `tunnel-routing.v1` 回源、TinyUFO 缓存与源站错误页 |
| `components/edge/src/policy/` | 站点认证、Basic Auth、PoW 校验、WAF DAG 编排、限流与 Service Worker（安全检测与 SCEF 评分委派 `openflare-security`） |
| `components/edge/src/pages/`、`geoip.rs`、`telemetry/` | Pages 拉取校验与 Range/ETag 服务、GeoIP MMDB 自动更新、`AccessLogBuffer`/`AccessLogSpool`、`HostCollector` 与实时日志流 |
| `components/shared/probe/` | `ProbeSupervisor` 与 `probe-worker` 隔离探测执行器、双向 SSRF 校验及发包预算 |
| `components/shared/security/` | `openflare-security` 公共检测与风险评估库：策略模式 `DetectionEngine` 抽象（`ZentinelEngine` / `CompositeEngine` / `FixtureEngine`）、vendored OWASP CRS 4.30、有界请求体预处理、脱敏请求预览、IP/UA/路径特征原语及 SCEF v2.1 P0 四层证据评分策略引擎 |
| `internal/openflare/edgeconfig/`、`internal/apps/openflare/agent/` | 控制面快照编译、`/tls/keys` 私钥下发与 `config_sync v1` 资源提供者 |
