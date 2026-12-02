#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../.."
version="${1:?usage: package-openflare-compute.sh VERSION}"
[[ "$version" =~ ^[0-9A-Za-z]+([.-][0-9A-Za-z]+)*$ ]]
case "$(uname -s):$(uname -m)" in
  Linux:x86_64) arch=amd64 ;;
  Linux:aarch64) arch=arm64 ;;
  *) echo 'Compute packaging requires an amd64 or arm64 Linux build host' >&2; exit 1 ;;
esac

binary=bin/openflare-compute
[[ "$("$binary" --version)" == "openflare-compute ${version#compute-v}" ]]
name="openflare-compute_${version}_linux_${arch}"
stage="$(mktemp -d)"
trap 'rm -rf -- "$stage"' EXIT
package="$stage/$name"
mkdir -p "$package/scripts" dist
install -m 0755 "$binary" "$package/openflare-compute"
install -m 0755 scripts/install-openflare-compute.sh "$package/scripts/"
cp LICENSE "$package/"
printf '%s\n' "$version" > "$package/VERSION"
(cd "$package" && sha256sum openflare-compute scripts/install-openflare-compute.sh > SHA256SUMS)
tar -C "$stage" -czf "dist/${name}.tar.gz" "$name"
