#!/usr/bin/env bash
# Builds the release archives: scripts/release.sh <version> <out-dir>
#
# For linux/amd64, darwin/arm64 and darwin/amd64 (tar.gz) and windows/amd64 (zip)
# it builds the Server, installs the locked Backend next to it with
# tools/backendfetch, writes THIRD_PARTY_NOTICES with tools/notices and packs one
# archive per platform. It then writes SHA256SUMS for all of them. Needs network (Backend download, Go module proxy), Go, tar
# and zip. Run it from anywhere; <out-dir> must be empty or not exist.
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: $0 <version> <out-dir>" >&2
  exit 2
fi
version=$1
out=$2
if ! [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]; then
  echo "release.sh: version must look like 1.2.3 (no leading v): $version" >&2
  exit 2
fi
for tool in go tar zip sha256sum; do
  command -v "$tool" > /dev/null || { echo "release.sh: $tool is required" >&2; exit 1; }
done

mkdir -p "$out"
out=$(cd "$out" && pwd)
if [ -n "$(ls -A "$out")" ]; then
  echo "release.sh: $out is not empty" >&2
  exit 1
fi
cd "$(dirname "$0")/.."
stage=$(mktemp -d)
scratch=$(mktemp -d)
trap 'rm -rf "$stage" "$scratch"' EXIT

backend_tag=$(sed -n 's/^  "tag": "\(.*\)",$/\1/p' backend.lock.json)
[ -n "$backend_tag" ] || { echo "release.sh: no tag in backend.lock.json" >&2; exit 1; }
backend_name="roman-16/proton-cli $backend_tag"

sums=()
for platform in linux/amd64 windows/amd64 darwin/arm64 darwin/amd64; do
  os=${platform%/*}
  arch=${platform#*/}
  slug="${os}_${arch}"
  exe=""
  [ "$os" = windows ] && exe=".exe"
  name="proton-calendar-mcp_${version}_${slug}"
  dir="$stage/$name"
  mkdir -p "$dir"

  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -mod=readonly -trimpath \
    -ldflags "-s -w -X main.version=$version" -o "$dir/proton-calendar-mcp$exe" ./cmd/proton-calendar-mcp
  go run -mod=readonly ./tools/backendfetch --target "$dir" --platform "$platform"
  # The notices tool starts no process, so the Go commands run here.
  list="$stage/$slug.modules"
  (GOOS=$os GOARCH=$arch CGO_ENABLED=0 go list -deps \
    -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./cmd/proton-calendar-mcp > "$list")
  go run -mod=readonly ./tools/notices modules --server "$list" --backend "$dir/backend/proton$exe" > "$stage/$slug.paths"
  # Outside any module, so that the downloads do not depend on this one.
  # shellcheck disable=SC2046
  (cd "$scratch" && GOFLAGS=-mod=mod GOWORK=off go mod download -json $(cat "$stage/$slug.paths")) > "$stage/$slug.downloads"
  go run -mod=readonly ./tools/notices render --server "$list" --backend "$dir/backend/proton$exe" \
    --backend-name "$backend_name" --goos "$os" --goarch "$arch" --downloads "$stage/$slug.downloads" \
    --goroot "$(go env GOROOT)" --out "$dir/THIRD_PARTY_NOTICES"
  cp LICENSE README.md "$dir/"
  cp -r docs "$dir/docs"

  if [ "$os" = windows ]; then
    (cd "$stage" && zip -qr "$out/$name.zip" "$name")
    sums+=("$name.zip")
  else
    tar -C "$stage" -czf "$out/$name.tar.gz" "$name"
    sums+=("$name.tar.gz")
  fi
done

(cd "$out" && sha256sum "${sums[@]}" > SHA256SUMS)
echo "release.sh: wrote $out"
ls -l "$out"
