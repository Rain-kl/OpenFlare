#!/usr/bin/env bash
# Fetch remote datasets from Rain-kl/OpenFlare-Data release assets (default: tag `latest`).
# Centralizes the upstream release URL, asset names, retry policy, and SHA-256 verification
# so future repository or asset-layout changes only require updating this script.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BASE_URL="${OPENFLARE_DATA_BASE_URL:-https://github.com/Rain-kl/OpenFlare-Data/releases/download/latest}"
OUT_DIR="${OPENFLARE_DATA_OUT_DIR:-${ROOT}/dist/openflare-data}"
PRESET="${OPENFLARE_DATA_PRESET:-}"
VERIFY_SHA256="${OPENFLARE_DATA_VERIFY_SHA256:-true}"
USER_AGENT="${OPENFLARE_DATA_UA:-OpenFlare-Data-Fetcher/1.0 (+https://github.com/Rain-kl/OpenFlare)}"

usage() {
  cat <<'EOF'
Usage: fetch-openflare-data.sh [options] [asset ...]

Options:
  --out-dir DIR       Output directory (env: OPENFLARE_DATA_OUT_DIR)
  --base-url URL      Release download base URL (env: OPENFLARE_DATA_BASE_URL)
                      Default: https://github.com/Rain-kl/OpenFlare-Data/releases/download/latest
  --preset NAME       Predefined asset group: dns-geoip | edge-geoip | bgptools | all
                      (env: OPENFLARE_DATA_PRESET)
  --no-verify         Skip SHA-256 verification against SHA256SUMS
                      (env: OPENFLARE_DATA_VERIFY_SHA256=false)
  -h, --help          Show this help message

Examples:
  fetch-openflare-data.sh --out-dir dist/geoip --preset dns-geoip
  fetch-openflare-data.sh --out-dir dist/data GeoLite2-Country.mmdb GeoLite2-ASN.mmdb
EOF
}

ASSETS=()

append_asset() {
  local name="$1"
  local existing
  if [[ -z "$name" || "$name" == "." || "$name" == ".." || "$name" == */* ]]; then
    echo "[openflare-data] ERROR: invalid asset name: ${name}" >&2
    exit 1
  fi
  for existing in "${ASSETS[@]+"${ASSETS[@]}"}"; do
    if [[ "$existing" == "$name" ]]; then
      return 0
    fi
  done
  ASSETS+=("$name")
}

apply_preset() {
  case "$1" in
    dns-geoip)
      append_asset "GeoLite2-Country.mmdb"
      append_asset "GeoLite2-City.mmdb"
      append_asset "GeoLite2-ASN.mmdb"
      ;;
    edge-geoip)
      append_asset "GeoLite2-Country.mmdb"
      append_asset "GeoLite2-City.mmdb"
      ;;
    bgptools)
      append_asset "bgptools-asns.csv"
      append_asset "bgptools-tags.txt"
      append_asset "bgptools-asn-tags.txt"
      append_asset "bgptools-table.jsonl.gz"
      ;;
    all)
      apply_preset "dns-geoip"
      apply_preset "bgptools"
      ;;
    *)
      echo "[openflare-data] ERROR: unknown preset: $1 (expected dns-geoip, edge-geoip, bgptools, or all)" >&2
      exit 1
      ;;
  esac
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out-dir)
      [[ $# -ge 2 ]] || { echo "[openflare-data] ERROR: --out-dir requires a value" >&2; exit 1; }
      OUT_DIR="$2"
      shift 2
      ;;
    --base-url)
      [[ $# -ge 2 ]] || { echo "[openflare-data] ERROR: --base-url requires a value" >&2; exit 1; }
      BASE_URL="$2"
      shift 2
      ;;
    --preset)
      [[ $# -ge 2 ]] || { echo "[openflare-data] ERROR: --preset requires a value" >&2; exit 1; }
      PRESET="$2"
      shift 2
      ;;
    --no-verify)
      VERIFY_SHA256="false"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    --)
      shift
      while [[ $# -gt 0 ]]; do
        append_asset "$1"
        shift
      done
      ;;
    -*)
      echo "[openflare-data] ERROR: unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
    *)
      append_asset "$1"
      shift
      ;;
  esac
done

BASE_URL="${BASE_URL%/}"

if [[ -n "$PRESET" ]]; then
  apply_preset "$PRESET"
fi

if [[ ${#ASSETS[@]} -eq 0 ]]; then
  echo "[openflare-data] ERROR: no assets requested; specify --preset or asset names" >&2
  usage >&2
  exit 1
fi

mkdir -p "$OUT_DIR"

TMP_DIR="$(mktemp -d "${OUT_DIR}/.openflare-data.XXXXXX")"
cleanup() {
  rm -rf -- "$TMP_DIR"
}
trap cleanup EXIT

sha256_file() {
  local path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$path" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$path" | awk '{print $1}'
  else
    echo "[openflare-data] ERROR: sha256sum or shasum is required for verification" >&2
    exit 1
  fi
}

download_file() {
  local url="$1"
  local dest="$2"
  local tmp="${dest}.tmp"
  local code
  code="$(curl -sSL --connect-timeout 15 --max-time 300 -A "$USER_AGENT" -o "$tmp" -w '%{http_code}' "$url" || true)"
  if [[ "$code" == "403" || "$code" == "429" ]]; then
    rm -f "$tmp"
    echo "[openflare-data] ERROR: ${url} returned HTTP ${code}; skipping retries" >&2
    return 1
  fi
  if [[ ! "$code" =~ ^2[0-9]{2}$ || ! -s "$tmp" ]]; then
    rm -f "$tmp"
    code="$(curl -sSL --retry 2 --retry-delay 2 --connect-timeout 15 --max-time 300 -A "$USER_AGENT" -o "$tmp" -w '%{http_code}' "$url" || true)"
  fi
  if [[ "$code" =~ ^2[0-9]{2}$ && -s "$tmp" ]]; then
    mv -f "$tmp" "$dest"
    return 0
  fi
  rm -f "$tmp"
  echo "[openflare-data] ERROR: failed to download ${url} (HTTP ${code:-0})" >&2
  return 1
}

CHECKSUMS_FILE=""
if [[ "$VERIFY_SHA256" == "true" ]]; then
  CHECKSUMS_FILE="${TMP_DIR}/SHA256SUMS"
  echo "[openflare-data] fetching checksums from ${BASE_URL}/SHA256SUMS"
  download_file "${BASE_URL}/SHA256SUMS" "$CHECKSUMS_FILE"
fi

expected_sha256() {
  local asset="$1"
  awk -v target="$asset" '
    {
      name = $2
      sub(/^\*/, "", name)
      if (name == target) {
        print tolower($1)
        found = 1
        exit
      }
    }
    END {
      if (!found) exit 1
    }
  ' "$CHECKSUMS_FILE"
}

for asset in "${ASSETS[@]}"; do
  url="${BASE_URL}/${asset}"
  staged="${TMP_DIR}/${asset}"
  dest="${OUT_DIR}/${asset}"
  echo "[openflare-data] downloading ${asset} from ${url}"
  download_file "$url" "$staged"
  if [[ "$VERIFY_SHA256" == "true" ]]; then
    expected="$(expected_sha256 "$asset")" || {
      echo "[openflare-data] ERROR: ${asset} not listed in SHA256SUMS" >&2
      exit 1
    }
    actual="$(sha256_file "$staged" | tr '[:upper:]' '[:lower:]')"
    if [[ "$actual" != "$expected" ]]; then
      echo "[openflare-data] ERROR: SHA-256 mismatch for ${asset} (expected ${expected}, got ${actual})" >&2
      exit 1
    fi
  fi
  chmod 0644 "$staged"
  mv -f "$staged" "$dest"
  size="$(wc -c <"$dest" | tr -d ' ')"
  echo "[openflare-data] ready -> ${dest} (${size} bytes)"
done
