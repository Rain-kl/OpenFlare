OpenFlare Edge 采用基于共享内存的**零重载配置热同步**：在控制台修改站点规则并保存后，边缘代理进程不会重启，也不会中断现有长连接。

### 1. 给代理规则添加自定义请求头

1. 回到控制台，进入左侧菜单的 **规则管理**。
2. 打开已创建的站点 **Killercoda Demo Site** 详情页，在反向代理配置中找到 **自定义请求头**。
3. 填入以下请求头规则（每行一条 `Key: Value` 格式）并保存：

```text
X-OpenFlare-Demo: hello-openflare
```{{copy}}

> Edge 节点默认通过高频增量同步 / WebSocket 推送接收变更，保存后数秒内即可生效。

---

### 2. 验证零重载生效与进程运行状态

在右侧终端执行以下命令，查看上游源站实际收到的 `X-OpenFlare-Demo` 请求头是否已包含 `hello-openflare`：

```bash
curl -s -H "Host: demo.example.com" http://127.0.0.1:8080/headers
```{{exec}}

再检查 `openflare-edge` 容器的运行时长，你会看到容器自启动以来**未曾重启**，配置已经在运行态平滑切换：

```bash
docker ps --filter name=openflare-edge --format "table {{.Names}}\t{{.Status}}"
```{{exec}}

点击本步骤底部的 **Check** 按钮即可完成本关校验。

---

### 3. 自由探索（可选）

现在这台环境完全归你自由操作，你还可以继续尝试：

- 在 **规则管理 → 安全防护 / WAF** 为演示站点开启客户端 **PoW 人机验证**或访问限流规则。
- 在 **源站地址** 与 **规则管理** 新建多上游负载或自定义响应策略。
- 通过 `docker logs openflare-edge`{{exec}} 观察 Edge 节点的增量同步日志。
