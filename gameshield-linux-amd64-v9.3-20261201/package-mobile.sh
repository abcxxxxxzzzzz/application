#!/usr/bin/env bash
# GameShield 移动端 SDK 构建脚本（gomobile bind）
#
# 用法:
#   ./package-mobile.sh android [版本号]    -> dist/gameshield-android-<版本>.aar
#   ./package-mobile.sh ios     [版本号]    -> dist/GameShield.xcframework（需 macOS + Xcode）
#   ./package-mobile.sh all     [版本号]
#
# 前置条件:
#   Android: Go 1.21+、Android SDK、Android NDK（设 ANDROID_HOME / ANDROID_NDK_HOME）
#   iOS:     macOS + Xcode（Linux/Windows 上无法构建）
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

TARGET="${1:-android}"
VERSION="${2:-1.0.0}"
OUT="$ROOT/dist"
mkdir -p "$OUT"

GO_BIN="${GO_BIN:-go}"
if ! command -v "$GO_BIN" >/dev/null 2>&1; then
  if [ -x "/c/Users/Administrator/WorkBuddy AI/tools_clean_tmp/go/bin/go.exe" ]; then
    GO_BIN="/c/Users/Administrator/WorkBuddy AI/tools_clean_tmp/go/bin/go.exe"
  else
    echo "Go not found. Set GO_BIN=/path/to/go" >&2
    exit 1
  fi
fi
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"

# ---------------------------------------------------------------- 环境检查
check_common() {
  local gomobile="$("$GO_BIN" env GOPATH)/bin/gomobile"
  if [ ! -x "$gomobile" ] && ! command -v gomobile >/dev/null 2>&1; then
    cat >&2 <<'EOF'
[FAIL] 未找到 gomobile，先安装：

  go install golang.org/x/mobile/cmd/gomobile@latest
  gomobile init

如果提示找不到命令，把 $(go env GOPATH)/bin 加进 PATH。
EOF
    exit 1
  fi
  echo "  [OK] gomobile 已就绪"
}

check_android() {
  if [ -z "${ANDROID_HOME:-}" ] && [ -z "${ANDROID_SDK_ROOT:-}" ]; then
    echo "  [WARN] 未设置 ANDROID_HOME，gomobile 可能找不到 SDK/NDK" >&2
  else
    echo "  [OK] Android SDK: ${ANDROID_HOME:-$ANDROID_SDK_ROOT}"
  fi
  if [ -z "${ANDROID_NDK_HOME:-}" ]; then
    echo "  [WARN] 未设置 ANDROID_NDK_HOME，建议指向 NDK 目录（如 \$ANDROID_HOME/ndk/25.2.9519653）" >&2
  else
    echo "  [OK] Android NDK: $ANDROID_NDK_HOME"
  fi
}

# ---------------------------------------------------------------- 构建
build_android() {
  echo "==> 构建 Android AAR"
  check_common
  check_android
  local out="$OUT/gameshield-android-${VERSION}.aar"
  "$GO_BIN" run golang.org/x/mobile/cmd/gomobile bind \
    -target=android \
    -androidapi 21 \
    -javapkg=com.gameshield \
    -ldflags="-s -w" \
    -o "$out" \
    ./mobile
  echo "    ok  $(basename "$out")"
}

build_ios() {
  echo "==> 构建 iOS XCFramework"
  if [ "$(uname -s)" != "Darwin" ]; then
    echo "  [SKIP] iOS 只能在 macOS + Xcode 上构建（当前: $(uname -s)）" >&2
    return 0
  fi
  check_common
  local out="$OUT/GameShield.xcframework"
  rm -rf "$out"
  "$GO_BIN" run golang.org/x/mobile/cmd/gomobile bind \
    -target=ios \
    -ldflags="-s -w" \
    -o "$out" \
    ./mobile
  echo "    ok  $(basename "$out")"
}

case "$TARGET" in
  android) build_android ;;
  ios)     build_ios ;;
  all)     build_android; build_ios ;;
  *)
    echo "usage: ./package-mobile.sh [android|ios|all] [版本号]" >&2
    exit 2
    ;;
esac

echo ""
echo "==> 完成，产物在 dist/"
ls -lh "$OUT" | grep -Ei "aar|xcframework" || true
echo ""
echo "接入说明见 sdk/mobile/INTEGRATION-MOBILE.md"
