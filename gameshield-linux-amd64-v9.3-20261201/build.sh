#!/usr/bin/env bash
# GameShield 一键打包脚本 (Git Bash / Linux / macOS)
# 用法: ./build.sh [linux|windows|darwin|all]  默认 all
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

GO_BIN="${GO_BIN:-go}"
command -v "$GO_BIN" >/dev/null 2>&1 || {
  # 兼容本机便携版 Go
  if [ -x "/c/Users/Administrator/WorkBuddy AI/tools_clean_tmp/go/bin/go.exe" ]; then
    GO_BIN="/c/Users/Administrator/WorkBuddy AI/tools_clean_tmp/go/bin/go.exe"
  else
    echo "Go not found. Set GO_BIN=/path/to/go" >&2; exit 1
  fi
}
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
export CGO_ENABLED=0

TARGET="${1:-all}"
# 当前平台二进制的后缀 (Git Bash on Windows 需 .exe)
case "$(uname -s 2>/dev/null || true)" in
  MINGW*|MSYS*|CYGWIN*) EXT=".exe" ;;
  *) EXT="" ;;
esac
mkdir -p bin

build_for() {
  local os="$1"
  local arch="$2"
  local ext="$3"
  local dir="bin/$os-$arch"
  mkdir -p "$dir"
  echo "==> building $os/$arch ..."
  for spec in \
    "console:./cmd/console" \
    "edge-gateway:./cmd/edge-gateway" \
    "goshield-demo:./sdk/goshield/cmd/demo" \
    "shield-sidecar:./cmd/shield-sidecar"; do
    name="${spec%%:*}"
    src="${spec#*:}"
    GOOS="$os" GOARCH="$arch" "$GO_BIN" build -trimpath -ldflags="-s -w" \
      -o "$dir/$name$ext" "$src"
    echo "    ok  $dir/$name$ext"
  done
  # 附带的配置与脚本
  cp deploy/*.yaml "$dir/" 2>/dev/null || true
  cp deploy/geoip_cidr.csv deploy/geoip_city.csv "$dir/" 2>/dev/null || true
}

case "$TARGET" in
  linux)   build_for linux amd64 "" ;;
  windows) build_for windows amd64 ".exe" ;;
  darwin)  build_for darwin amd64 ""; build_for darwin arm64 "" ;;
  all)
    build_for linux amd64 ""
    build_for windows amd64 ".exe"
    build_for darwin amd64 ""
    build_for darwin arm64 ""
    ;;
  *) echo "usage: $0 [linux|windows|darwin|all]" >&2; exit 1 ;;
esac

echo ""
echo "==> current platform binaries (bin/) ..."
for spec in \
  "console:./cmd/console" \
  "edge-gateway:./cmd/edge-gateway" \
  "goshield-demo:./sdk/goshield/cmd/demo" \
  "shield-sidecar:./cmd/shield-sidecar"; do
  name="${spec%%:*}"; src="${spec#*:}"
  "$GO_BIN" build -trimpath -ldflags="-s -w" -o "bin/$name$EXT" "$src"
  echo "    ok  bin/$name$EXT"
done

echo ""
echo "Build finished. Artifacts under bin/"
ls -lh bin/ | head -30
