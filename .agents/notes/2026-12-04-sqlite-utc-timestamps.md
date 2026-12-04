# SQLite 非 UTC 时区时间戳规范化

SQLite 将 GORM `time.Time` 按带时区偏移的文本比较，本地时区（如 `+08:00`）写入或查询的 `last_seen_at`、`lease_expires_at` 会与 `+00:00` UTC 字符串在字典序上产生错误大小判断，导致 `ReconcileEdgeTunnelAttachments` 与 OFC 窗口查询失配。

统一由 `newGORMConfig().NowFunc` 返回 `time.Now().UTC()`，并在心跳写入、OFC 窗口构造以及 `VerifyEdgeTunnelReport` / `ReconcileEdgeTunnelAttachments` / `ListTunnelIngressEdges` / `SaveRuntime` 等边界显式归一化为 `.UTC()`。
