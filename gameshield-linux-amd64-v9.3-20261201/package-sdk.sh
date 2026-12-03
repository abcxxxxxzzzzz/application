#!/usr/bin/env bash
# GameShield Java 客户端 SDK 交付包
#
# 用法: ./package-sdk.sh [版本号]      默认 1.0.0
# 产物: dist/gameshield-sdk-java-<版本>.zip
#
# 这个包只给「APP 开发方」，不含 console / edge-gateway / 数据库脚本，
# 只含 Java SDK jar + 各平台 sidecar 二进制 + 示例源码 + 集成文档。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

VERSION="${1:-1.0.0}"
PKGNAME="gameshield-sdk-java-${VERSION}"
STAGE="$ROOT/.pkg-stage/$PKGNAME"
OUT="$ROOT/dist"
ARCHIVE="$OUT/$PKGNAME.zip"

echo "==> 清理暂存目录"
rm -rf "$STAGE"
mkdir -p "$STAGE/lib" "$STAGE/bin" "$STAGE/examples" "$OUT"

# ---------------------------------------------------------------- sidecar 多平台
GO_BIN="${GO_BIN:-go}"
if ! command -v "$GO_BIN" >/dev/null 2>&1; then
  if [ -x "/c/Users/Administrator/WorkBuddy AI/tools_clean_tmp/go/bin/go.exe" ]; then
    GO_BIN="/c/Users/Administrator/WorkBuddy AI/tools_clean_tmp/go/bin/go.exe"
  else
    echo "Go not found. Set GO_BIN=/path/to/go" >&2
    exit 1
  fi
fi
export CGO_ENABLED=0
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"

echo "==> 编译各平台 shield-sidecar"
for spec in \
  "linux-amd64:linux:amd64:" \
  "linux-arm64:linux:arm64:" \
  "windows-amd64:windows:amd64:.exe" \
  "darwin-amd64:darwin:amd64:" \
  "darwin-arm64:darwin:arm64:"; do
  IFS=':' read -r dir goos goarch ext <<< "$spec"
  mkdir -p "$STAGE/bin/$dir"
  out="$STAGE/bin/$dir/shield-sidecar${ext}"
  GOOS="$goos" GOARCH="$goarch" "$GO_BIN" build -trimpath -ldflags="-s -w" \
    -o "$out" ./cmd/shield-sidecar
  chmod 755 "$out" 2>/dev/null || true
  echo "    ok  bin/$dir/shield-sidecar${ext}"
done

# ---------------------------------------------------------------- Java jar
echo "==> 编译 Java SDK (目标 Java 8)"
JAVAC="${JAVAC:-javac}"
CLASSES="$ROOT/sdk/java/target/classes"
if command -v "$JAVAC" >/dev/null 2>&1; then
  rm -rf "$CLASSES"
  mkdir -p "$CLASSES"
  if "$JAVAC" --release 8 -encoding UTF-8 -nowarn -d "$CLASSES" \
       sdk/java/src/main/java/com/gameshield/*.java 2>/dev/null; then
    echo "    ok  classes (--release 8)"
  elif "$JAVAC" -encoding UTF-8 -nowarn -d "$CLASSES" \
       sdk/java/src/main/java/com/gameshield/*.java 2>/dev/null; then
    echo "    ok  classes (默认版本)"
  else
    echo "    !! javac 编译失败" >&2
    exit 1
  fi
else
  echo "    !! 未找到 javac, 无法编译 Java SDK" >&2
  exit 1
fi

STAGE="$STAGE" CLASSES="$CLASSES" PKGNAME="$PKGNAME" python3 - <<'PY'
import os, zipfile
stage = os.environ["STAGE"]
base = os.environ["CLASSES"]
out = os.path.join(stage, "lib", "gameshield-java-1.0.0.jar")
manifest = (
    "Manifest-Version: 1.0\n"
    "Implementation-Title: GameShield Java SDK\n"
    "Implementation-Version: 1.0.0\n"
    "\n"
)
with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
    z.writestr("META-INF/MANIFEST.MF", manifest)
    for root, _, files in os.walk(base):
        for f in sorted(files):
            if f.endswith(".class"):
                p = os.path.join(root, f)
                z.write(p, os.path.relpath(p, base))
print("    ok  lib/gameshield-java-1.0.0.jar")
PY

# ---------------------------------------------------------------- 示例与文档
echo "==> 复制示例与文档"
cp sdk/java/examples/GameShieldDemo.java "$STAGE/examples/"
cp sdk/java/INTEGRATION.md "$STAGE/" 2>/dev/null || true
cp sdk/java/README.md "$STAGE/README-SDK.md" 2>/dev/null || true

cat > "$STAGE/examples/run-demo.sh" <<'EOF'
#!/usr/bin/env bash
# 在开发机上跑通集成示例
# 用法: ./run-demo.sh <AppKey> <AppSecret> [调度地址]
set -euo pipefail
cd "$(dirname "$0")/.."

KEY="${1:?usage: ./run-demo.sh <AppKey> <AppSecret> [SchedulerURL]}"
SECRET="${2:?usage: ./run-demo.sh <AppKey> <AppSecret> [SchedulerURL]}"
SCHEDULER="${3:-http://127.0.0.1:8080}"

case "$(uname -s)" in
  Linux*)   OS=linux ;;
  Darwin*)  OS=darwin ;;
  MINGW*|MSYS*|CYGWIN*) OS=windows ;;
  *)        echo "unsupported OS: $(uname -s)"; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  arm64|aarch64) ARCH=arm64 ;;
  *) echo "unsupported arch: $(uname -m)"; exit 1 ;;
esac

SIDECAR="bin/${OS}-${ARCH}/shield-sidecar"
[ "$OS" = "windows" ] && SIDECAR="$SIDECAR.exe"

echo "==> sidecar: $SIDECAR"
javac --release 8 -encoding UTF-8 -cp lib/gameshield-java-1.0.0.jar \
      -d /tmp/gs-demo examples/GameShieldDemo.java
java -cp "lib/gameshield-java-1.0.0.jar:/tmp/gs-demo" \
     -Dgs.sidecar="$SIDECAR" -Dgs.scheduler="$SCHEDULER" \
     demo.GameShieldDemo
EOF
chmod 755 "$STAGE/examples/run-demo.sh"

cat > "$STAGE/README.txt" <<EOF
GameShield Java SDK ${VERSION}
================================

给 APP 开发方的最小集成包。三样东西：

  lib/gameshield-java-1.0.0.jar   Java SDK（零第三方依赖，Java 8+）
  bin/<平台>/shield-sidecar       协议栈进程（已按平台编好，直接随 APP 分发）
  examples/GameShieldDemo.java    可直接照抄的集成示例
  INTEGRATION.md                  集成手册（含"切后台会不会断""WS 能不能长连"）

快速开始
--------
1) 把 lib/*.jar 加进工程依赖
2) 把 bin/ 里对应平台的 shield-sidecar 放到 APP 安装目录
3) 照 examples/GameShieldDemo.java 写：
     GameShieldClient gs = GameShieldClient.init(appKey, appSecret, opts);
     gs.startLocalPort("login", 7777);
   然后把游戏里"连服务器域名"改成"连 127.0.0.1:7777"

支持平台
--------
  linux/amd64, linux/arm64, windows/amd64, darwin/amd64, darwin/arm64
  Android / iOS 无法启动独立进程，需改用 gomobile 方案，见 INTEGRATION.md

排障
----
  sidecar 日志默认打到 stderr（前缀 [sidecar]），出错先看这里。
EOF

# ---------------------------------------------------------------- 打包
echo "==> 生成 $PKGNAME.zip"
STAGE="$STAGE" ARCHIVE="$ARCHIVE" PKGNAME="$PKGNAME" python3 - <<'PY'
import os, stat, zipfile

stage = os.environ["STAGE"]
archive = os.environ["ARCHIVE"]
root_name = os.environ["PKGNAME"]

with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as z:
    for d, dirs, files in os.walk(stage):
        dirs.sort()
        for f in sorted(files):
            p = os.path.join(d, f)
            rel = os.path.relpath(p, stage).replace("\\", "/")
            arc = root_name + "/" + rel
            info = zipfile.ZipInfo.from_file(p, arc)
            mode = 0o644
            if rel.endswith(".sh") or rel.startswith("bin/"):
                mode = 0o755
            info.external_attr = (stat.S_IFREG | mode) << 16
            info.compress_type = zipfile.ZIP_DEFLATED
            with open(p, "rb") as fh:
                z.writestr(info, fh.read())
print("    ok  " + os.path.basename(archive))
PY

echo ""
echo "==> 完成"
ls -lh "$ARCHIVE" | awk '{print $5, $9}'
echo ""
echo "包内结构:"
ARCHIVE="$ARCHIVE" python3 - <<'PY'
import os, zipfile
with zipfile.ZipFile(os.environ["ARCHIVE"]) as z:
    for info in z.infolist():
        mode = (info.external_attr >> 16) & 0o777
        print("  %-58s %6d B  %s" % (info.filename, info.file_size, oct(mode)))
PY
