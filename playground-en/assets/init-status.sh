#!/usr/bin/env bash
set -euo pipefail

STATUS_FILE="${OPENFLARE_STATUS_FILE:-/tmp/openflare-init.status}"
EVENTS_FILE="${OPENFLARE_EVENTS_FILE:-/tmp/openflare-init.events}"
FAILED_FILE="${OPENFLARE_FAILED_FILE:-/tmp/openflare-init.failed}"
READY_FILE="${OPENFLARE_READY_FILE:-/tmp/openflare-ready}"
LOG_FILE="${OPENFLARE_LOG_FILE:-/tmp/openflare-init.log}"
DEMO_ENV_FILE="${OPENFLARE_DEMO_ENV_FILE:-/tmp/openflare-demo.env}"

if [ -t 1 ]; then
  C_RESET=$'\033[0m'
  C_BOLD=$'\033[1m'
  C_DIM=$'\033[2m'
  C_CYAN=$'\033[36m'
  C_GREEN=$'\033[32m'
  C_YELLOW=$'\033[33m'
  C_RED=$'\033[31m'
else
  C_RESET=""
  C_BOLD=""
  C_DIM=""
  C_CYAN=""
  C_GREEN=""
  C_YELLOW=""
  C_RED=""
fi

TOTAL_STEPS=7
START_TS="$(date +%s)"

print_header() {
  printf '%s================================================================%s\n' "$C_CYAN" "$C_RESET"
  printf '  %sOpenFlare Sandbox — Initialization%s\n' "$C_BOLD" "$C_RESET"
  printf '  %sInitial image pull typically takes 1-2 minutes.%s\n' "$C_DIM" "$C_RESET"
  printf '%s================================================================%s\n\n' "$C_CYAN" "$C_RESET"
}

print_phase() {
  local phase="$1"
  case "$phase" in
    waiting-assets)
      printf '%s[1/%d]%s Waiting for Docker daemon and sandbox assets...\n' "$C_CYAN" "$TOTAL_STEPS" "$C_RESET"
      ;;
    checking-compose)
      printf '%s[2/%d]%s Checking Docker Compose availability...\n' "$C_CYAN" "$TOTAL_STEPS" "$C_RESET"
      ;;
    preparing-config)
      printf '%s[3/%d]%s Generating session secret and runtime config...\n' "$C_CYAN" "$TOTAL_STEPS" "$C_RESET"
      ;;
    starting-server)
      printf '%s[4/%d]%s Pulling and starting Valkey, OpenFlare Server, and Demo Origin...\n' "$C_CYAN" "$TOTAL_STEPS" "$C_RESET"
      ;;
    seeding-demo)
      printf '%s[5/%d]%s Seeding demo node, origin, domain, and proxy route...\n' "$C_CYAN" "$TOTAL_STEPS" "$C_RESET"
      printf '      %s-> Console is ready; you can sign in now via the left link.%s\n' "$C_YELLOW" "$C_RESET"
      ;;
    starting-edge)
      printf '%s[6/%d]%s Starting OpenFlare Edge container...\n' "$C_CYAN" "$TOTAL_STEPS" "$C_RESET"
      ;;
    waiting-edge)
      printf '%s[7/%d]%s Waiting for Edge snapshot sync and proxy check...\n' "$C_CYAN" "$TOTAL_STEPS" "$C_RESET"
      ;;
  esac
}

print_summary() {
  if [ -f "$DEMO_ENV_FILE" ]; then
    # shellcheck disable=SC1090
    source "$DEMO_ENV_FILE"
  fi

  local elapsed=$(( $(date +%s) - START_TS ))
  local console_url="${CONSOLE_URL:-http://127.0.0.1:3000}"
  local edge_url="${EDGE_URL:-http://127.0.0.1:8080}"

  printf '\n%s================================================================%s\n' "$C_GREEN" "$C_RESET"
  printf '  %s[OK] OpenFlare Sandbox is Ready%s %s(%ds)%s\n' "$C_BOLD$C_GREEN" "$C_RESET" "$C_DIM" "$elapsed" "$C_RESET"
  printf '%s----------------------------------------------------------------%s\n' "$C_GREEN" "$C_RESET"
  printf '  %-15s %s\n' "Console URL :" "$console_url"
  printf '  %-15s %s\n' "Edge Proxy  :" "$edge_url"
  printf '  %-15s %s\n' "Demo Host   :" "demo.example.com"
  printf '  %-15s %s\n' "Admin Login :" "admin / 12345678"
  printf '  %-15s %s\n' "Init Log    :" "$LOG_FILE"
  printf '%s----------------------------------------------------------------%s\n' "$C_GREEN" "$C_RESET"
  printf '  %sNext:%s Open the Console URL on the left or click %sSTART%s.\n' "$C_BOLD" "$C_RESET" "$C_BOLD" "$C_RESET"
  printf '%s================================================================%s\n' "$C_GREEN" "$C_RESET"
}

print_header

processed_lines=0
last_status=""

while true; do
  if [ -f "$EVENTS_FILE" ]; then
    mapfile -t lines < "$EVENTS_FILE"
    while [ "$processed_lines" -lt "${#lines[@]}" ]; do
      phase="${lines[$processed_lines]}"
      processed_lines=$((processed_lines + 1))
      if [ -n "$phase" ] && [ "$phase" != "$last_status" ]; then
        last_status="$phase"
        print_phase "$phase"
      fi
    done
  elif [ -f "$STATUS_FILE" ]; then
    current_status="$(cat "$STATUS_FILE" 2>/dev/null || true)"
    if [ -n "$current_status" ] && [ "$current_status" != "$last_status" ]; then
      last_status="$current_status"
      print_phase "$current_status"
    fi
  fi

  if [ -f "$FAILED_FILE" ]; then
    printf '\n%s[ERROR] Initialization failed:%s %s\n' "$C_RED$C_BOLD" "$C_RESET" "$(cat "$FAILED_FILE")"
    printf 'Recent log output (%s):\n' "$LOG_FILE"
    tail -n 40 "$LOG_FILE" || true
    exit 1
  fi

  if [ -f "$READY_FILE" ]; then
    break
  fi

  sleep 0.5
done

print_summary
