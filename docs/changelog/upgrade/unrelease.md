# 未发版升级说明（unrelease）

## 从内嵌 SmartDNS 迁移至独立 `openflare-dns`

`v4.4.2` 之后的版本移除了控制面内嵌 Go DNS 引擎、托管子进程启动逻辑以及 `smartdns.*` / `SMARTDNS_*` 启动配置项，主控 `openflare-server` 不再监听 `53` 端口。数据库系统设置 `smartdns_enabled`（默认 `true`）仅控制 SmartDNS 功能开关，与已移除的环境变量 `SMARTDNS_ENABLED` 不同。

升级前若正在使用内嵌 SmartDNS，请按以下顺序迁移：

1. 先按 [部署 OpenFlare DNS](../../deployment/openflare-dns.md) 部署独立 `openflare-dns` 实例并接入当前主控，在控制台 **DNS 管理 > SmartDNS > 权威实例** 确认状态为 **在线**（连接 HTTPS 主控时请使用包含 Rustls 后端修复的版本，如 `dns-v1.2.2-canary.334` 及以上或对应的正式版，并确认日志出现 `connected SmartDNS control WebSocket`）。
2. 将宿主机 `53/udp` 与 `53/tcp` 端口映射从主控容器切换至 `openflare-dns` 容器；如权威地址变更，同步更新父域委派 `NS` 对应的 `A`/`AAAA` 记录。
3. 升级主控后，移除主控 `.env` / `config.yaml` 中已失效的 `SMARTDNS_*` / `smartdns.*` 配置项，并在 **权威实例** 列表中删除残留的 `embedded（已退役）` 旧记录。
4. 通过 `dig @<SMARTDNS_IP> <DELEGATION_DOMAIN> NS` 和 `dig @<SMARTDNS_IP> <HOST>.<DELEGATION_DOMAIN> A` 确认权威应答正常。
