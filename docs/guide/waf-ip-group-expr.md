# 自动 IP 组规则语法

按时间窗口聚合访问日志并执行 Expr 布尔表达式，将命中异常特征的公网 IP 自动写入 WAF **IP 匹配**组。

## 查看与管理成员

管理员在「威胁情报 → IP 组」按组名、地址或 CIDR 筛选，选择一行可在列表下方预览规则与前五条成员。窄屏列表保留组名、状态和操作，完整信息见详情。进入详情可查看配置、同步时间、WAF 引用数，搜索或导出成员。点击地址或网段打开对应的 IP 画像，点击画像标签可返回具体分组；在 IP 画像详情操作栏中也可点击「添加到 IP 组」，直接在当前页面勾选或取消自定义手动分组。

自定义组支持选择本页成员并批量移除。自动组和订阅组下次刷新时，符合条件的记录可能再次出现。内置组由评分或官方订阅维护，不能手工改成员或删除。自定义订阅的完整地址仅在编辑时显示。

## 新建和编辑自定义组

在列表选择「新建 IP 组」，或在分组详情选择「编辑」。组名也是 IP 画像中的标签。按用途选择一种成员来源：

- **手动**：输入单个地址或批量粘贴 IP、CIDR，用换行、空格、逗号或分号分隔。同一 IP 或同一网段的不同写法会合并为一条。修正提示的无效地址后再提交。摘要按地址范围合并重叠的 IPv4 网段，IPv6 单列条目数。
- **订阅**：填入来源地址，选择文本或 JSON。按需设置 JSON 映射规则、初始成员和同步间隔。临时切换到其他类型再切回来，已填的订阅地址仍会保留。
- **自动**：在编辑器中编写下方的 Expr 配置，或添加预设规则。「测试规则」只查询草稿的匹配结果，不保存配置，也不改写成员。测试中修改草稿后，请重新测试，以查看新规则的结果。

保存后进入分组详情。点击「返回」或「取消」放弃本次修改。

## 内置高风险 IP 组

在「威胁情报 → IP 组」选择 **High-risk IP**。它定期读取 IP 画像中的最新有效评分，不执行下方的请求表达式。阈值为 0 至 100 的整数，默认 70，同步间隔默认 5 分钟且支持手动立即同步。每次同步会全量替换组内成员，只保留分数严格高于阈值的公网 IP；分数等于阈值、评分未完成或非公网地址均不入组。修改阈值或停用会清空旧成员，等待下次同步重新拉取；仅调整同步间隔时保留现有成员。

组名就是画像中的标签。只有显式引用该组的 WAF 规则才会影响流量；加入分组本身不会拦截请求。

## 官方订阅

官方地址库与自定义订阅共用同步任务，默认停用。在「威胁情报 → IP 组」启用后，下一轮任务会拉取首批成员，随后按设置间隔刷新，默认一天一次。可立即同步。收到部分响应、下载失败、格式不符或空列表时保留上次成功的成员。只有网段实际变化才通知节点刷新。停用后成员保留，画像不再显示该组标签。

| 来源 | 收录范围 |
| :--- | :--- |
| [Cloudflare CDN](https://www.cloudflare.com/ips/) | 公布的 CDN IPv4、IPv6 网段 |
| [Cloudflare WARP ingress](https://developers.cloudflare.com/cloudflare-one/team-and-resources/devices/cloudflare-one-client/deployment/firewall/) | Cloudflare One 客户端连接 WireGuard 和 MASQUE 的通用入口。不能用这些网段识别 WARP 用户的出口地址 |
| [Google](https://developers.google.com/crawling/docs/crawlers-fetchers/verify-google-requests) | 通用爬虫、特殊爬虫、用户触发的抓取、由 Google 运行的用户触发抓取、用户触发的智能体，分成五个订阅 |
| [Applebot](https://search.developer.apple.com/applebot.json)、[Bingbot](https://www.bing.com/toolbox/bingbot.json) | 各自公开的爬虫网段 |
| [GPTBot](https://openai.com/gptbot.json)、[OAI-SearchBot](https://openai.com/searchbot.json)、[ChatGPT-User](https://openai.com/chatgpt-user.json) | 分别标记模型训练抓取、搜索抓取、用户触发的访问 |

标签仅表示地址落在当前网段中，不能据此认定请求者身份。官方订阅仅允许修改启用状态与同步周期，如需其他地址或映射规则请新建自定义订阅。

## 1. 配置结构与过滤口径

| 字段 | 类型 | 说明 |
| :--- | :--- | :--- |
| `lookback` | string | 回溯窗口（Go Duration 语法，如 `30m`、`1h`），默认 `1h`，上限 `30` 天（兼容旧整数字段 `lookback_minutes`） |
| `ttl` | int | 成员有效期（秒）。`-1`、`0` 或省略表示永久有效；填写正整数（如 `3600`、`86400`）时，IP 再次命中规则会重置剩余有效期，到期后由后台每 5 分钟巡检任务自动移除（即使未到下一次规则同步间隔也会提前清理并下发节点） |
| `rules` | array | 规则列表；任一条规则返回 `true` 即收录该 IP 或重置其剩余有效期 |
| `rules[].name` | string | 用于控制台展示与错误提示的规则名称 |
| `rules[].expr` | string | 返回布尔值的 Expr 表达式 |

评估与 **测试规则** 均按规范化 `remote_addr` 聚合，并自动跳过私网 IPv4、IPv6 ULA、回环、链路本地、未指定、组播及广播地址（含 IPv4-mapped IPv6）；定时任务会自动清理不符合该口径的历史记录。若某 IP 的异常请求仍在 `lookback` 窗口内，连续执行的规则同步会再次命中并顺延其到期时间。

## 2. 可用变量与函数

| 标识符 | 类型 | 说明 |
| :--- | :--- | :--- |
| `ip` | string | 当前评估的客户端 IP |
| `request_count` | number | 窗口内总请求数 |
| `status_404_count` | number | 返回 HTTP `404` 的请求数 |
| `status_404_ratio` | number | `404` 请求占比（`0` 到 `1`，如 `0.8` 表示 80%） |
| `ip_host_count` | number | `Host` 头为纯 IP 字面量（如 `203.0.113.10`）的请求数 |
| `ip_host_ratio` | number | 纯 IP `Host` 请求占比（`0` 到 `1`） |
| `client_error_count` | number | `4xx` 响应总数 |
| `server_error_count` | number | `5xx` 响应总数 |
| `last_seen_unix` | number | 窗口内最近一次请求的 Unix 秒级时间戳 |
| `StatusCount(code)` | number | 指定状态码（`403`）或状态分类（`"4xx"`）计数 |
| `StatusRatio(code)` | number | 指定状态码（`502`）或状态分类（`"5xx"`）占比（`0` 到 `1`） |

## 3. 运算符与内置预设

| 运算符 | 含义 | 示例 |
| :--- | :--- | :--- |
| `>`、`>=`、`<`、`<=` | 数值比较 | `request_count > 100` |
| `==`、`!=` | 等值比较 | `ip != "203.0.113.10"` |
| `&&`、`||`、`!` | 逻辑与、或、非 | `request_count > 100 && StatusRatio(404) >= 0.8` |
| `in`、`not in` | 列表成员判断 | `ip not in ["203.0.113.10", "198.51.100.20"]` |
| `()` | 优先级分组 | `(client_error_count > 80 && request_count > 100) || server_error_count > 30` |

编辑器内置两条常用预设：

| 预设名称 | 表达式 |
| :--- | :--- |
| 单 IP 高频 404 扫描 | `request_count > 100 && StatusRatio(404) >= 0.8` |
| 单 IP 直连 IP 访问 | `ip_host_count > 50 && ip_host_ratio > 0.5` |

组合示例：

```json
{
  "lookback": "2h",
  "ttl": 86400,
  "rules": [
    {
      "name": "Single-IP high-frequency 404 scanning",
      "expr": "request_count > 100 && StatusRatio(404) >= 0.8"
    },
    {
      "name": "High error ratio excluding trusted IPs",
      "expr": "ip not in [\"203.0.113.10\", \"198.51.100.20\"] && request_count > 100 && (StatusRatio(\"4xx\") >= 0.8 || StatusRatio(\"5xx\") >= 0.3)"
    }
  ]
}
```

## 4. 使用建议

- 上线前先用较短 `lookback` 与宽松阈值点击 **测试规则** 预览命中名单，避免误封。
- 自动 IP 组会保留未到期成员并在再次命中时重置剩余有效期，仅自动移除到期或非公网地址；长期白名单或需人工精确维护的永久封禁请放在手动 IP 组中，并在 WAF 规则流里联合引用。
