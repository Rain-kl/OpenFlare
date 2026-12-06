#!/usr/bin/env bash
set -euo pipefail

curl -fsS -H "Host: demo.example.com" http://127.0.0.1:8080/headers \
  | grep -Eq '^X-OpenFlare-Demo:[[:space:]]*[^[:space:]]+'
