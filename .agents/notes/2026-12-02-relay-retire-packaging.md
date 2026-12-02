# 停止打包独立 Relay

Tunnel 发布仍沿用原 `tunnel-v*` 标签和归档名称，包内只含 `openflared`。Edge 与测试继续链接 Rathole 服务端库。移除独立进程入口、镜像和安装更新命令，保留卸载脚本供已有服务接管后使用。

TCP、UDP 和 HTTP 在新版 Edge 接入完成后可脱离原进程运行。升级期间仍支持已安装的 Relay，直到原地址完成接管且数据库兼容逻辑退役。
