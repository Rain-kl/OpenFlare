# SmartDNS 智能解析

通过权威委派、区域拓扑与节点实时状态实现智能 `A`/`AAAA` 调度，支持内嵌或独立实例部署。

## 1. 部署与启用

- **内嵌模式（轻量场景）**：在 Server 配置中设置 `smartdns.enabled: true`（默认监听 `:53`）并开放宿主机 `53/UDP` 与 `53/TCP`。
- **独立模式（生产推荐）**：按 [部署 SmartDNS](../deployment/openflare-dns.md) 在专用节点部署 `openflare-dns` 并通过 Discovery Token 自动注册。

> Linux 若启用 `systemd-resolved` 占用 `53` 端口，需停用其 Stub Listener 后再启动 SmartDNS。

## 2. 控制台配置

1. 打开 **DNS 管理** > **SmartDNS** > **权威实例**，确认至少一个实例状态为 **在线**（可在 **运行概览** 查看在线实例数、QPS 与缓存命中率）。
2. 在 **调度策略** 选择预设策略（**智能分配策略** / **容量负载均衡策略**）或新建自定义策略。
3. 在 **委派设置** 填写全局委派子域（如 `sdns.example.com`）与 NS 主机名（如 `ns1.example.com`），调整默认 TTL（默认 `60s`）并保存启用。

![SmartDNS 运行概览与查询监控](../assets/images/smartdns-overview.png)

4. 在 **DNS 管理** > **DNS 解析** 的 **指向分组** 中，将目标域名分组指向对应的 **SmartDNS** 策略，系统会自动生成委派子域下的 `CNAME` 目标：

![DNS 解析指向分组与 SmartDNS 策略绑定](../assets/images/dns-resolution.png)

## 3. 注册商委派与硬性约束

| 约束项 | 说明 |
| :--- | :--- |
| NS 主机名位置 | 委派记录中的 NS 主机名必须在被委派子域之外；若使用主域自身 NS，需配置 Glue 记录 |
| 站点绑定方式 | 将站点域名通过 **仅 DNS**（关闭上游代理）的 `CNAME` 指向被委派子域（如 `www.example.com -> www.edge.example.com`） |
| 传输协议 | SmartDNS 实例与防火墙必须同时放行 `53/UDP` 与 `53/TCP` |
| Apex 根域名 | 标准 DNS 不允许根域直接设置 `CNAME`，需依赖注册商 ALIAS/ANAME/CNAME 展平或转用支持厂商的直接托管 |
| 启用顺序 | 先确认实例在线并通过本地解析验证，再向注册商添加 `NS` 委派记录 |

## 4. 策略编排变量（可选）

在 **解析策略** DAG 中可结合客户端与请求属性定义过滤、权重（`latency`、`load`、`geo`）及标签偏好（`use_tag_weights`）：

| 变量 | 说明 | 示例 |
| :--- | :--- | :--- |
| `client.country` / `client.region` | 客户端国家（ISO 2 位）与省份/区域 | `"CN"`、`"California"` |
| `client.asn` | 客户端自治系统号 | `4134` |
| `client.ip_family` | 请求来源 IP 协议族 | `"v4"` / `"v6"` |
| `domain` / `qtype` | 查询域名与记录类型 | `"www.example.com"`、`"A"` |

* **标签权重**：打开「边缘节点 → 标签管理」，可搜索已有标签或按类型筛选。新增普通标签时，展开「颜色、描述与其他设置」可修改默认权重，再到节点编辑中绑定标签。`use_tag_weights` 开启后，SmartDNS 按普通标签倍率调整权重。区域标签的权重固定为 1，可用于标记接入或执行节点。Edge 可添加多个区域标签，Compute 实例可添加一个执行区标签。
* **标签筛选**：在策略中选择普通或区域标签。候选节点匹配任一所选标签即可进入评分和备用池。策略按标签 ID 保存，改名后继续生效。无匹配节点时返回空结果。
* **质量分析关闭时**：当全局 **网络质量分析与情报数据集**（默认关闭）处于关闭状态时，质量评估统一返回一致的基线参考值，使各节点延迟得分一致，SmartDNS 实际依据 **节点负载** 与 **地理位置** 计算调度结果。

### 按分支设置应答

在 **可视化流程** 中选中分支连接的 **动作节点**，在 **分支应答** 中设置 **最大应答数**（1–16）和 **TTL**（10–86400 秒）。留空会沿用当前值，初始值来自 **基本设置**。智能调度命中探索时，实际 TTL 还会受探索上限约束。

例如，将 `client.country == "CN"` 分支连到国内动作，选择 CN2 节点标签并将最大应答数设为 `3`。将默认分支连到海外动作，选择国际节点标签、智能质量优选，并将最大应答数设为 `1`。各分支可以独立设置 TTL。应答数是上限，实际数量取决于可用节点。

## 5. 验证与排错

可在 SmartDNS 控制台右上角点击 **决策模拟器**，输入查询域名与客户端 / ECS IP 实时查看命中策略、候选节点评分过程及最终应答 IP：

![SmartDNS 决策模拟器与候选节点评分明细](../assets/images/smartdns-simulator.png)

也可使用命令行验证实际权威解析返回：

```sh
dig @<SMARTDNS_IP> www.edge.example.com A +short
dig +trace www.edge.example.com A
```

| 现象 | 排查方向 |
| :--- | :--- |
| 解析超时 / `SERVFAIL` | 确认 `openflare-dns` 进程在线且防火墙同时放行 `53/UDP` 与 `53/TCP` |
| 返回 `NXDOMAIN` | 检查委派域名是否已启用，以及站点路由或全局记录是否已绑定到 SmartDNS |
| 命中节点与预期不符 | 确认客户端公网 IP 具备 GeoIP/ASN 信息，并检查节点状态或策略过滤条件是否排除了目标节点 |
| UDP 正常但 TCP 失败 | 确认云安全组与宿主机防火墙允许 `53/TCP`，供大响应包与 `+trace` 降级回退 |

网络探测与节点品质来源参见 [网络质量与探测工具](./network-tools.md)，内部架构参见 [SmartDNS 架构设计](../design/smartdns-design.md)。
