#!/usr/bin/env bash
# Download open network intelligence databases (GeoIP/ASN MMDB + bgp.tools routing/ASN tables)
# from the Rain-kl/OpenFlare-Data release relay for Docker images, releases, or local seeding.
# NOTE: CAIDA AS-Relationships datasets are NEVER bundled here due to redistribution restrictions.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_DIR="${NETINTEL_OUT_DIR:-${ROOT}/dist/netintel}"
OPENFLARE_DATA_BASE_URL="${OPENFLARE_DATA_BASE_URL:-https://github.com/Rain-kl/OpenFlare-Data/releases/latest/download}"
GEOIP_SOURCE="${NETINTEL_GEOIP_SOURCE:-fyralabs}"
NETINTEL_UA="OpenFlare-NetIntel/1.0 (+https://github.com/Rain-kl/OpenFlare)"
SKIP_BGPTOOLS="${NETINTEL_SKIP_BGPTOOLS:-false}"
INCLUDE_TAG_MEMBERS="${NETINTEL_INCLUDE_TAG_MEMBERS:-true}"

mkdir -p "${OUT_DIR}"

sha256_file() {
  local path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$path" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$path" | awk '{print $1}'
  else
    echo ""
  fi
}

file_size() {
  wc -c <"$1" | tr -d ' '
}

download_raw() {
  local url="$1"
  local dest="$2"
  local ua="${3:-OpenFlare-NetIntel/1.0 (+https://github.com/Rain-kl/OpenFlare)}"
  local tmp="${dest}.tmp"
  local code
  code="$(curl -sSL --connect-timeout 15 --max-time 300 -A "$ua" -o "$tmp" -w '%{http_code}' "$url" || true)"
  if [ "$code" = "403" ] || [ "$code" = "429" ]; then
    rm -f "$tmp"
    echo "[netintel] ERROR: ${url} returned HTTP ${code}; skipping retries" >&2
    return 1
  fi
  if [ "$code" -lt 200 ] || [ "$code" -ge 300 ] || [ ! -s "$tmp" ]; then
    rm -f "$tmp"
    code="$(curl -sSL --retry 2 --retry-delay 2 --connect-timeout 15 --max-time 300 -A "$ua" -o "$tmp" -w '%{http_code}' "$url" || true)"
  fi
  if [ "${code:-0}" -ge 200 ] && [ "${code:-0}" -lt 300 ] && [ -s "$tmp" ]; then
    mv "$tmp" "$dest"
    return 0
  fi
  rm -f "$tmp"
  return 1
}

download_mmdb() {
  local name="$1"
  local url="$2"
  local dest="${OUT_DIR}/$3"
  local stage="${dest}.staged"
  if download_raw "$url" "$stage"; then
    local sz
    sz="$(file_size "$stage")"
    if [ "${sz:-0}" -ge 1024 ] && LC_ALL=C grep -qa $'\xab\xcd\xefMaxMind\.com' "$stage"; then
      mv "$stage" "$dest"
      echo "[netintel] ${name} downloaded -> ${dest} (${sz} bytes)"
      return 0
    fi
    rm -f "$stage"
    echo "[netintel] ERROR: ${name} failed MMDB format/size validation" >&2
  fi
  if [ -s "$dest" ]; then
    echo "[netintel] ${name} download failed, keeping existing ${dest}" >&2
    return 0
  fi
  echo "[netintel] ERROR: ${name} failed from ${url}" >&2
  return 1
}

COUNTRY_FILE=""
COUNTRY_URL=""
COUNTRY_LICENSE=""
CITY_FILE=""
CITY_URL=""
CITY_LICENSE=""
ASN_FILE=""
ASN_URL=""
ASN_LICENSE=""

case "${GEOIP_SOURCE}" in
  fyralabs)
    COUNTRY_FILE="GeoLite2-Country.mmdb"
    COUNTRY_URL="${GEOIP_MMDB_URL:-${OPENFLARE_DATA_BASE_URL}/GeoLite2-Country.mmdb}"
    COUNTRY_LICENSE="CC BY-SA 4.0 / MaxMind GeoLite2 EULA"
    CITY_FILE="GeoLite2-City.mmdb"
    CITY_URL="${GEOIP_CITY_MMDB_URL:-${OPENFLARE_DATA_BASE_URL}/GeoLite2-City.mmdb}"
    CITY_LICENSE="CC BY-SA 4.0 / MaxMind GeoLite2 EULA"
    ASN_FILE="GeoLite2-ASN.mmdb"
    ASN_URL="${GEOIP_ASN_MMDB_URL:-${OPENFLARE_DATA_BASE_URL}/GeoLite2-ASN.mmdb}"
    ASN_LICENSE="CC BY-SA 4.0 / MaxMind GeoLite2 EULA"
    download_mmdb "GeoLite2-Country" "$COUNTRY_URL" "$COUNTRY_FILE" & pid_country=$!
    download_mmdb "GeoLite2-City" "$CITY_URL" "$CITY_FILE" & pid_city=$!
    download_mmdb "GeoLite2-ASN" "$ASN_URL" "$ASN_FILE" & pid_asn=$!
    mmdb_status=0
    wait "$pid_country" || mmdb_status=1
    wait "$pid_city" || mmdb_status=1
    wait "$pid_asn" || mmdb_status=1
    (( mmdb_status == 0 ))
    ;;
  sapics)
    COUNTRY_FILE="sapics-country.mmdb"
    COUNTRY_URL="${GEOIP_MMDB_URL:-${OPENFLARE_DATA_BASE_URL}/sapics-country.mmdb}"
    COUNTRY_LICENSE="PDDL-1.0 (sapics/ip-location-db)"
    ASN_FILE="sapics-asn.mmdb"
    ASN_URL="${GEOIP_ASN_MMDB_URL:-${OPENFLARE_DATA_BASE_URL}/sapics-asn.mmdb}"
    ASN_LICENSE="PDDL-1.0 (sapics/ip-location-db)"
    download_mmdb "sapics-country" "$COUNTRY_URL" "$COUNTRY_FILE" & pid_country=$!
    download_mmdb "sapics-asn" "$ASN_URL" "$ASN_FILE" & pid_asn=$!
    mmdb_status=0
    wait "$pid_country" || mmdb_status=1
    wait "$pid_asn" || mmdb_status=1
    (( mmdb_status == 0 ))
    ;;
  *)
    echo "[netintel] unsupported NETINTEL_GEOIP_SOURCE: ${GEOIP_SOURCE} (expected fyralabs or sapics)" >&2
    exit 1
    ;;
esac

ASNS_FILE="bgptools-asns.csv"
ASNS_URL="${OPENFLARE_DATA_BASE_URL}/bgptools-asns.csv"
TAGS_FILE="bgptools-tags.txt"
TAGS_URL="${OPENFLARE_DATA_BASE_URL}/bgptools-tags.txt"
ASN_TAGS_FILE="bgptools-asn-tags.txt"
ASN_TAGS_URL="${OPENFLARE_DATA_BASE_URL}/bgptools-asn-tags.txt"
TABLE_FILE="bgptools-table.jsonl.gz"
TABLE_URL="${OPENFLARE_DATA_BASE_URL}/bgptools-table.jsonl.gz"

if [ "${SKIP_BGPTOOLS}" != "true" ]; then
  if download_raw "$ASNS_URL" "${OUT_DIR}/${ASNS_FILE}" "$NETINTEL_UA"; then
    echo "[netintel] bgp.tools asns.csv downloaded -> ${OUT_DIR}/${ASNS_FILE} ($(file_size "${OUT_DIR}/${ASNS_FILE}") bytes)"
  else
    echo "[netintel] ERROR: failed to download ${ASNS_URL}" >&2
    exit 1
  fi

  if download_raw "$TAGS_URL" "${OUT_DIR}/${TAGS_FILE}" "$NETINTEL_UA"; then
    echo "[netintel] bgp.tools tags.txt downloaded -> ${OUT_DIR}/${TAGS_FILE} ($(file_size "${OUT_DIR}/${TAGS_FILE}") bytes)"
  else
    echo "[netintel] ERROR: failed to download ${TAGS_URL}" >&2
    exit 1
  fi

  if [ "${INCLUDE_TAG_MEMBERS}" = "true" ]; then
    if download_raw "$ASN_TAGS_URL" "${OUT_DIR}/${ASN_TAGS_FILE}" "$NETINTEL_UA"; then
      echo "[netintel] bgp.tools tag memberships downloaded -> ${OUT_DIR}/${ASN_TAGS_FILE} ($(file_size "${OUT_DIR}/${ASN_TAGS_FILE}") bytes)"
    else
      echo "[netintel] ERROR: failed to download ${ASN_TAGS_URL}" >&2
      exit 1
    fi
  fi

  tmp_table_gz="${OUT_DIR}/${TABLE_FILE}.staged"
  if download_raw "$TABLE_URL" "$tmp_table_gz" "$NETINTEL_UA" && gzip -t "$tmp_table_gz" 2>/dev/null; then
    mv "$tmp_table_gz" "${OUT_DIR}/${TABLE_FILE}"
    echo "[netintel] bgp.tools table.jsonl.gz downloaded -> ${OUT_DIR}/${TABLE_FILE} ($(file_size "${OUT_DIR}/${TABLE_FILE}") bytes)"
  else
    rm -f "$tmp_table_gz"
    echo "[netintel] ERROR: failed to download valid gzip archive ${TABLE_URL}" >&2
    exit 1
  fi
fi

now_unix="$(date -u +%s)"
manifest_tmp="${OUT_DIR}/manifest.json.tmp"
{
  printf '{\n  "generated_at_unix": %s,\n  "geoip_source": "%s",\n  "datasets": {\n' "$now_unix" "$GEOIP_SOURCE"
  first=true
  emit_entry() {
    local key="$1"
    local filename="$2"
    local source_url="$3"
    local license="$4"
    if [ -z "$filename" ] || [ ! -s "${OUT_DIR}/${filename}" ]; then
      return 0
    fi
    local sha size
    sha="$(sha256_file "${OUT_DIR}/${filename}")"
    size="$(file_size "${OUT_DIR}/${filename}")"
    if [ "$first" = "true" ]; then
      first=false
    else
      printf ',\n'
    fi
    printf '    "%s": {\n      "filename": "%s",\n      "source_url": "%s",\n      "license": "%s",\n      "sha256": "%s",\n      "size_bytes": %s,\n      "fetched_at_unix": %s\n    }' \
      "$key" "$filename" "$source_url" "$license" "$sha" "$size" "$now_unix"
  }
  emit_entry "geoip_country" "$COUNTRY_FILE" "$COUNTRY_URL" "$COUNTRY_LICENSE"
  emit_entry "geoip_city" "$CITY_FILE" "$CITY_URL" "$CITY_LICENSE"
  emit_entry "geoip_asn" "$ASN_FILE" "$ASN_URL" "$ASN_LICENSE"
  if [ "${SKIP_BGPTOOLS}" != "true" ]; then
    emit_entry "bgptools_asns" "$ASNS_FILE" "$ASNS_URL" "bgp.tools (Attribution Required)"
    emit_entry "bgptools_tags" "$TAGS_FILE" "$TAGS_URL" "bgp.tools (Attribution Required)"
    emit_entry "bgptools_asn_tags" "$ASN_TAGS_FILE" "$ASN_TAGS_URL" "bgp.tools (Attribution Required)"
    emit_entry "bgptools_table" "$TABLE_FILE" "$TABLE_URL" "bgp.tools (Attribution Required)"
  fi
  printf '\n  }\n}\n'
} > "${manifest_tmp}"
mv "${manifest_tmp}" "${OUT_DIR}/manifest.json"
echo "[netintel] manifest written -> ${OUT_DIR}/manifest.json"
