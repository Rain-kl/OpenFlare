### 1. 通过 OpenFlare Edge 访问演示站点

初始化脚本已为你预置演示源站（`Demo Origin` -> `demo-origin:80`）、域名绑定与代理规则 **Killercoda Demo Site**，并由 `openflare-edge` 在 `8080` 端口对外承接流量。

点击下方链接，在新标签页通过边缘节点访问演示站点：

[打开边缘代理演示站点]({{TRAFFIC_HOST1_8080}})

也可以在右侧终端通过 `curl` 查看上游回显的 `Host` 与请求头：

```bash
curl -i -H "Host: demo.example.com" http://127.0.0.1:8080/headers
```{{exec}}

---

### 2. 在控制台观测与自由探索

当前环境完全归你自由操作，你可以尝试：

- 打开 **访问日志** 与 **数据看板**，查看请求状态码、命中规则、耗时及实时趋势。
- 进入 **规则管理**，编辑 **Killercoda Demo Site** 的代理配置或自定义请求头，保存后用上方 `curl` 命令验证配置热同步生效。
- 为演示站点配置 **WAF 安全防护**、**PoW 人机验证**或访问限流规则。
- 在终端执行 `docker logs openflare-edge`{{exec}} 观察 Edge 节点的配置同步与运行日志。
