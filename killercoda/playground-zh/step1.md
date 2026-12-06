### 1. 确认沙箱容器已全部运行

点击下方命令查看容器状态，确认 `openflare-server`、`openflare-edge`、`openflare-demo-origin` 与 `valkey` 均处于运行状态：

```bash
docker compose -f /root/openflare-demo/docker-compose.yaml --profile edge ps
```{{exec}}

> 初始化脚本日志保存在 `/tmp/openflare-init.log`，如有需要随时可执行 `cat /tmp/openflare-init.log`{{exec}} 查看。

---

### 2. 登录 OpenFlare 控制台

点击下方链接，在新标签页打开只属于当前沙箱的控制台：

[打开 OpenFlare 控制台]({{TRAFFIC_HOST1_3000}})

使用系统预置的默认管理员账号登录（首次演示环境无需立即修改密码）：

- **用户名**：`admin`
- **密码**：`12345678`

---

### 3. 观察集群与节点状态

登录后在左侧导航依次查看：

1. **数据看板**：可以看到初始化脚本预先发起的测试流量与整体节点健康状态。
2. **边缘节点**：列表中已有自动接入的真实边缘节点 `killercoda-edge-01`，点击进入详情可以查看 CPU/内存、当前配置同步版本号、应用记录与运行时状态。
