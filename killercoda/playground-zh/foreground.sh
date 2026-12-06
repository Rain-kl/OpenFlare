#!/usr/bin/env bash
set -euo pipefail

echo "正在为你初始化专属 OpenFlare 全栈实验环境（首次拉取镜像约需 1～2 分钟）..."

last_status=""
while [ ! -f /tmp/openflare-ready ]; do
  if [ -f /tmp/openflare-init.failed ]; then
    echo ""
    echo "[错误] 初始化失败：$(cat /tmp/openflare-init.failed)"
    echo "最近日志："
    tail -n 40 /tmp/openflare-init.log || true
    exit 1
  fi

  if [ -f /tmp/openflare-init.status ]; then
    current_status="$(cat /tmp/openflare-init.status 2>/dev/null || true)"
    if [ "$current_status" != "$last_status" ]; then
      last_status="$current_status"
      case "$current_status" in
        waiting-assets)    echo "-> 等待宿主环境与实验文件就绪..." ;;
        checking-compose)  echo "-> 检查 Docker Compose 运行环境..." ;;
        preparing-config)  echo "-> 生成独立密钥与运行时配置..." ;;
        starting-server)   echo "-> 启动 Valkey、OpenFlare Server 与演示源站..." ;;
        seeding-demo)      echo "-> 通过控制面 API 预置 Edge 节点、源站与站点规则..." ;;
        starting-edge)     echo "-> 启动 OpenFlare Edge 边缘代理容器..." ;;
        waiting-edge)      echo "-> 等待 Edge 节点拉取快照并打通代理链路..." ;;
      esac
    fi
  fi
  sleep 2
done

if [ -f /tmp/openflare-demo.env ]; then
  # shellcheck disable=SC1091
  source /tmp/openflare-demo.env
fi

echo ""
echo "================================================================"
echo "  OpenFlare 独立演示环境已就绪"
echo "  控制台地址: ${CONSOLE_URL:-http://127.0.0.1:3000}"
echo "  边缘节点入口: ${EDGE_URL:-http://127.0.0.1:8080}"
echo "  默认管理员: admin / 12345678"
echo "  请按照左侧步骤指引点击链接进入控制台体验完整功能。"
echo "================================================================"
