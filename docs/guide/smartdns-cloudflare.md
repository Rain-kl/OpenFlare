# 中国大陆直连，海外走 Cloudflare

访客始终打开 `https://www.example.com`。中国大陆直连 OpenFlare Edge，海外通常通过 Cloudflare 访问。CNAME 只改变解析路径，浏览器仍用 `www.example.com` 建立 HTTPS 连接。两条线路都要能为这个域名提供正确的证书和网站内容。

## 选哪种方案

| 场景 | 建议 | 需要接受的限制 |
| --- | --- | --- |
| 已有普通橙云，希望先用现有配置试跑 | 方案一，用三个分支区分中国大陆、Cloudflare 网络和其他来源 | 海外使用 1.1.1.1 的用户也可能直连。需在自己的区域实测回源 |
| 希望单独指定 Cloudflare 回源地址，避免把整个 AS13335 分到直连 | 方案二，用 Cloudflare for SaaS 的自定义主机名和默认源站，SmartDNS 只需两个分支 | 需验证主机名、证书和续期。地域分流下的完整接入尚未实测 |
| 要求严格按每个访客的实际所在地选路 | 两种方案都无法单靠 DNS 保证 | 查询可能来自公共解析器，多个用户还可能共享缓存 |

SmartDNS 收到有效的 ECS（EDNS Client Subnet）时可按客户端网段判断，否则通常只能看到递归解析器的出口。[1.1.1.1 通常不发送 ECS](https://developers.cloudflare.com/1.1.1.1/faq/)。SaaS 可以去掉 AS13335 这条特殊规则，仍无法补齐缺失的访客位置。

## 先准备网站和 DNS 委派

以下以 Cloudflare 托管的 `example.com` 为例。示例域名和保留地址都要换成实际值。已有 SmartDNS 委派时直接复用，跳过第 2、3 步。先用独立测试域名、策略和分组验证，保留线上原记录及代理状态。

1. 在 OpenFlare **网站管理 → 域名列表** 添加 `www.example.com`，按[配置反向代理](./proxy-config.md)绑定站点和浏览器信任的证书。确认所有候选 Edge 都能用这个域名提供服务。直连会公开节点 IP，直连请求不经过 Cloudflare 的 WAF 和缓存。
2. 按[部署 SmartDNS](../deployment/openflare-dns.md)接入权威实例。在 **DNS 管理 → SmartDNS → 委派设置** 填写委派子域 `sdns.example.com`、权威 NS 主机名 `ns1.example.com`，保存并启用。
3. 在 Cloudflare **DNS → 记录** 添加下表记录，再回到 OpenFlare 点击 **验证 NS 委派解析**。如果已绑定 DNS 账号，表中最后一条 NS 可改用 **一键配置** 同步。先核对完整列表，该操作会移除该子域下未列出的 NS。

| 类型 | 名称 | 内容 | 代理状态 |
| --- | --- | --- | --- |
| A | `ns1` | 权威 DNS 服务器的公网 IPv4，例如 `192.0.2.53` | 仅 DNS |
| AAAA | `ns1` | 同一权威服务可达的公网 IPv6，可选 | 仅 DNS |
| NS | `sdns` | `ns1.example.com` | 不适用 |

这里仅委派 `sdns` 子域。保留注册商处的域名服务器设置。每个公布的权威地址都应能通过 UDP 和 TCP 53 应答。只有 AAAA 的 NS 可能让部分递归解析器返回 `SERVFAIL`。

**网站双栈与权威 DNS 双栈分别配置。** 即使主控只有 IPv4，一台双栈 Edge 也可以同时提供 A 和 AAAA。Edge 自动上报本机地址和监听状态，公网可达性需另外验证。若只有 IPv4 可用，直连分支可以只返回 A，海外仍可由 Cloudflare 提供 IPv6。

## 在 OpenFlare 新建策略

1. 打开 **DNS 管理 → SmartDNS → 调度策略 → 新增策略**。在 **基本设置** 填写名称，关闭 **启用策略**。不要将测试策略设为默认。
2. **生效范围** 选 **按域名规则匹配**，填写计划使用的分组接入名 `global.sdns.example.com`。这里填的是 SmartDNS 实际收到的查询名。
3. 进入 **调度规则 → 可视化流程**，按 **查询入口 → 条件分支 → 调度动作 → DNS 应答** 连线。选择 **仅执行首个匹配分支**，默认分支放在最后。按下面任一方案配置后再校验、保存。

## 方案一　普通橙云，不使用 SaaS

### 配置 Cloudflare

在 **DNS → 记录** 添加一条 A 记录，名称填 `cf`，内容填可回源的 Edge IPv4，例如 `192.0.2.80`，代理状态选 **已代理**（橙云）。在 OpenFlare 将 `cf.example.com` 也绑定到同一站点，确保证书覆盖它。先单独访问 `https://cf.example.com` 验证橙云能回源。

实测区域已有覆盖业务域名的橙云通配记录和有效证书。不要为试验改动现有通配记录。能打开 `cf.example.com` 只验证了这个别名，仍需确认 Cloudflare 能处理原业务域名。

### 配置 SmartDNS

在条件节点中添加以下三个分支。确认权威实例已加载 GeoIP 和 ASN 数据，否则可能匹配不到 Cloudflare 网络。

| 顺序 | 条件分支 | 调度动作 |
| --- | --- | --- |
| 1 | 客户端区域组 → 中国大陆 | 返回节点 IP，选择直连 Edge |
| 2 | 客户端 ASN 编号 → `13335` | 返回节点 IP，选择可接受 Cloudflare 回源的 Edge |
| 3 | 默认分支（任意请求） | CNAME，目标主机名填 `cf.example.com` |

点击 **添加分支**，把 AS13335 放在默认分支上方。如果直连和回源使用同一批 Edge，将前两个分支连到同一个 **返回节点 IP** 动作即可。若用 **添加条件** 把两项放在同一分支，查询必须同时满足两个条件才会命中。只允许指定节点时，开启 **仅使用本分支节点池**。最后将每个动作连到 **DNS 应答**。

**为什么需要第 2 条？** 实测只配置中国大陆和默认分支时，海外 DNS 已经返回 Cloudflare 地址，但 Cloudflare 查找源站时又解析到了自己的地址，原域名返回 HTTP 403，错误页显示 [Error 1000](https://developers.cloudflare.com/support/troubleshooting/http-status-codes/cloudflare-1xxx-errors/error-1000/)。让来自 Cloudflare 网络的解析请求拿到真实源站 IP 后，回源恢复正常。

这条规则按 ASN 匹配，无法区分 Cloudflare 回源查询和 1.1.1.1 的普通查询。实测海外通过 1.1.1.1 也拿到了直连地址。若不能接受这个结果，评估方案二。不要把 AS13335 当作所有站点的默认配置。

## 方案二　Cloudflare for SaaS

此方案按 [Cloudflare for SaaS 接入文档](https://developers.cloudflare.com/cloudflare-for-platforms/cloudflare-for-saas/start/getting-started/)配置。示例用 `example.net` 表示已启用 SaaS 的服务商区域，用 `www.example.com` 表示访客访问的业务域名。分流后仅部分查询指向 SaaS，需要在目标区域验证 Cloudflare 能否持续识别该主机名。

### 配置独立回源和自定义主机名

1. 在服务商区域 `example.net` 创建橙云 A 记录 `fallback`，指向 Edge 的真实公网 IPv4。打开 **SSL/TLS → 自定义主机名（Custom Hostnames）**，将 **Fallback Origin** 设为 `fallback.example.net`，等待状态变为 `Active`。已有共享默认源站时先核对其他主机名的用途，避免覆盖。
2. 在同一区域创建橙云 CNAME，名称填 `customers`，目标填 `fallback.example.net`。后面给 SmartDNS 填的是 `customers.example.net`。默认源站不能指回 `www.example.com` 或 `global.sdns.example.com`。
3. 在 **Custom Hostnames** 添加 `www.example.com`，使用上述默认源站。每个业务域名分别添加。默认回源时 [Host 和 TLS SNI 均使用原业务域名](https://developers.cloudflare.com/cloudflare-for-platforms/cloudflare-for-saas/start/advanced-settings/custom-origin/)，因此 Edge 要能为 `www.example.com` 提供 HTTPS。
4. 分别完成下表两项验证。需要[实时验证](https://developers.cloudflare.com/cloudflare-for-platforms/cloudflare-for-saas/domain-support/hostname-validation/realtime-validation/)时，先将正在验证的主机名直接 CNAME 到 `customers.example.net`。主机名和证书均为 `Active` 后，再切到 SmartDNS，复查状态和两条线路。先用测试子域走完流程，正式域名需要单独验证。

| 检查项 | 操作 |
| --- | --- |
| [主机名所有权](https://developers.cloudflare.com/cloudflare-for-platforms/cloudflare-for-saas/domain-support/hostname-validation/) | 按控制台提示在业务域名的 DNS 区域添加验证记录，或通过指向 SaaS 的 CNAME 实时验证。若业务域名已在 Cloudflare 上且属于 [Orange-to-Orange（O2O）场景](https://developers.cloudflare.com/cloudflare-for-platforms/cloudflare-for-saas/domain-support/hostname-validation/pre-validation/)，需使用实时验证 |
| [证书签发与续期](https://developers.cloudflare.com/cloudflare-for-platforms/cloudflare-for-saas/security/certificate-management/issue-and-validate/renew-certificates/) | 按证书页面提供的名称和值配置 TXT，或在支持时使用委派 DCV 并保留其 CNAME。续期可能使用 HTTP 验证或新的 TXT 值，需跟踪验证状态。仅首次签发成功无法证明能自动续期 |

### 配置 SmartDNS

Cloudflare 按 Fallback Origin 回源，无需为 AS13335 单设分支。

| 顺序 | 条件分支 | 调度动作 |
| --- | --- | --- |
| 1 | 客户端区域组 → 中国大陆 | 返回节点 IP，选择直连 Edge |
| 2 | 默认分支（任意请求） | CNAME，目标主机名填 `customers.example.net` |

若切到 SmartDNS 后主机名或证书验证失败，先恢复已验证的 DNS 记录。Cloudflare 要求生产域名指向 SaaS 目标，不能假设多级 CNAME 加地域分流一定满足该要求。

## 发布所选方案

1. 点击 **校验决策流**，保存停用策略。在 **决策模拟器** 指定该策略和 `global.sdns.example.com`，分别模拟中国大陆和海外地址。普通橙云方案再用 `1.1.1.1` 检查 ASN 分支。确认所有未隔离的权威实例都已连接且支持 CNAME，再启用策略。
2. 在 **DNS 管理 → DNS 账号** 确认账号能管理 `example.com`。打开 **DNS 解析 → 新增指向分组**，分组名填 `global`，指向方式选 **SmartDNS 调度**，选择刚才的策略。**CNAME 目标主机名** 留空即可自动生成，保存后核对实际接入名。
3. 确认各权威实例已应用快照并能正确应答接入名。进入 **管理分组 → 添加域名**，选中 `www.example.com`，等待同步完成。若域名已在其他分组，使用 **移动**。在 Cloudflare 核对下表中的第一跳。

已有分组可直接改选策略。编辑共享策略时点击 **查看详情**，核对受影响的分组和域名。组内所有成员共用接入名，确保 CDN 能处理每个业务域名。只想测试一个域名时，将它单独分组。

若由自己维护 DNS 记录，可跳过分组同步。保留上面的按接入名匹配策略，核对权威应答后，在 Cloudflare 手动添加下表第一条 CNAME。同一条记录只用一种方式管理。

| 记录所在位置 | 查询名 | 预期结果 |
| --- | --- | --- |
| Cloudflare 业务区域 | `www.example.com` | **仅 DNS** 的 CNAME → `global.sdns.example.com`，不要给 `www` 开橙云 |
| SmartDNS 直连分支 | `global.sdns.example.com` | A 或 AAAA，取决于查询类型和可用节点地址 |
| SmartDNS 海外分支 | `global.sdns.example.com` | CNAME → `cf.example.com` 或 `customers.example.net`，由所选方案决定 |

若希望中国大陆只用 IPv4，在中国大陆分支内再按查询类型判断，AAAA 接 **返回无记录（NODATA）**，其余接节点动作。海外 CDN 分支的 A、AAAA 查询应返回同一个 CNAME。更多区域组合见 [SmartDNS 可视化策略教程](./smartdns.md)。

## 验证和回退

### 逐跳核对 DNS

将命令中的示例域名、权威地址和 Edge 地址换成实际值。先查接入名，再查业务域名。只查 `www` 的 CNAME 通常只能看到第一跳。已登录 [Cloudflare CLI](https://developers.cloudflare.com/cf/) 时，也可以用 `cf dns records list --zone example.com --name www.example.com` 核对第一跳的目标和 `proxied: false`。

```sh
# 分别从 UDP 和 TCP 检查委派子域的权威应答
dig @192.0.2.53 sdns.example.com NS +norecurse
dig @192.0.2.53 sdns.example.com SOA +norecurse +tcp

# 用 ECS 模拟中国大陆、海外和 Cloudflare 网络
dig @192.0.2.53 global.sdns.example.com A +subnet=223.5.5.0/24 +short
dig @192.0.2.53 global.sdns.example.com AAAA +subnet=223.5.5.0/24 +short
dig @192.0.2.53 global.sdns.example.com A +subnet=8.8.8.0/24 +short
dig @192.0.2.53 global.sdns.example.com AAAA +subnet=8.8.8.0/24 +short
dig @192.0.2.53 global.sdns.example.com A +subnet=1.1.1.0/24 +short

# 对照公共解析器返回的完整记录链
dig @8.8.8.8 www.example.com A +noall +answer
dig @1.1.1.1 www.example.com A +noall +answer
```

大陆网段应得到 Edge 地址，海外网段应得到所选方案的 CNAME。模拟 `1.1.1.0/24` 且识别为境外 AS13335 时，普通橙云方案应返回 Edge 地址，SaaS 方案应返回 SaaS 接入名。实际向 1.1.1.1 查询时，SmartDNS 看到的递归出口可能与模拟地址不同。

### 用原业务域名验证 HTTPS

将下方 `CF_IP` 替换为海外分支实际解析出的 Cloudflare IPv4。核对状态码和页面内容，经过 Cloudflare 的响应通常带有 `CF-Ray`。

```sh
curl -sS -D - -o /dev/null --resolve www.example.com:443:192.0.2.80 https://www.example.com/
curl -sS -D - -o /dev/null --resolve www.example.com:443:CF_IP https://www.example.com/
curl -4 -sS -D - -o /dev/null https://www.example.com/
curl -6 -sS -D - -o /dev/null https://www.example.com/
```

前两条命令固定连接地址，保留原域名和证书校验。去掉 `-o /dev/null` 可查看响应内容。最后两条命令在有相应网络的真实客户端上运行。只有 IPv4 的直连分支没有 AAAA 属于预期。

普通橙云实测中，东京和洛杉矶通过 Cloudflare IPv4、IPv6 访问原业务域名均返回 200，证书校验通过，静态页面与直连内容一致。中国大陆分支只用 ECS 模拟，仍需用大陆终端验证实际访问。

### 恢复原线路

已有 SmartDNS 分组先改回原策略。首次接入的域名通过原来的管理方式恢复原记录和代理状态，避免分组同步再次覆盖。确认权威快照和公共解析结果恢复，再清理临时配置。各跳 TTL 独立生效，直接删除分组或移出成员可能同时删除服务商的记录。
