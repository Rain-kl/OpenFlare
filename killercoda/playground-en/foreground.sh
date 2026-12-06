#!/usr/bin/env bash
set -euo pipefail

echo "Preparing your dedicated OpenFlare full-stack sandbox (initial image pull takes 1-2 minutes)..."

last_status=""
while [ ! -f /tmp/openflare-ready ]; do
  if [ -f /tmp/openflare-init.failed ]; then
    echo ""
    echo "[ERROR] Initialization failed: $(cat /tmp/openflare-init.failed)"
    echo "Recent log output:"
    tail -n 40 /tmp/openflare-init.log || true
    exit 1
  fi

  if [ -f /tmp/openflare-init.status ]; then
    current_status="$(cat /tmp/openflare-init.status 2>/dev/null || true)"
    if [ "$current_status" != "$last_status" ]; then
      last_status="$current_status"
      case "$current_status" in
        waiting-assets)    echo "-> Waiting for VM runtime and Killercoda assets..." ;;
        checking-compose)  echo "-> Checking Docker Compose availability..." ;;
        preparing-config)  echo "-> Generating session secret and runtime environment..." ;;
        starting-server)   echo "-> Starting Valkey, OpenFlare Server, and Demo Origin..." ;;
        seeding-demo)      echo "The console is ready. Use the link on the left to sign in while Edge starts." ;;
        starting-edge)     echo "-> Starting OpenFlare Edge container..." ;;
        waiting-edge)      echo "-> Waiting for Edge node snapshot sync and proxy readiness..." ;;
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
echo "  OpenFlare Sandbox is ready"
echo "  Console URL:     ${CONSOLE_URL:-http://127.0.0.1:3000}"
echo "  Edge Proxy URL:  ${EDGE_URL:-http://127.0.0.1:8080}"
echo "  Default Admin:   admin / 12345678"
echo "  Follow the guide on the left to open the console and begin."
echo "================================================================"
