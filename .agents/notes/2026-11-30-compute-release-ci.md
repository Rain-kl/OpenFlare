# Compute 独立发布

`compute-v*` 是发布版本来源。`make package-compute` 和 CI 使用同一打包入口。amd64、arm64 在 Debian 12 构建，发布归档和 GHCR 镜像复用同一二进制。手动重建指定标签不移动镜像通道。

仓库原有的预发布清理按已知组件收集 Git 标签，再删除表外 Release。Compute 显式跳过该清理，使正式版和 Canary 保持可安装。

安装脚本按 GitHub Release 和本机架构选包。更新只替换程序及随包安装脚本，保留 systemd 单元与节点令牌。切换后在本机检查控制 socket，启动失败时恢复旧二进制。Tunnel 模式沿用 `openflared` 账户访问 `0600` 的 Unix socket。
