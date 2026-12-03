#!/usr/bin/env bash
# GameShield Linux 发行包制作脚本
# 用法: ./package.sh [版本号]   默认 v3
# 产物: gameshield-linux-amd64-<版本>-<日期>.tar.gz (+ zip，如系统有 zip/python3)
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"
VERSION="${1:-v3}"
DATE="$(date +%Y%m%d)"
PKGNAME="gameshield-linux-amd64-${VERSION}-${DATE}"
export PKGNAME
STAGE="$ROOT/.pkg-stage/$PKGNAME"
OUT="$ROOT/dist"
ARCHIVE="$OUT/$PKGNAME"

echo "==> 清理暂存目录"
rm -rf "$STAGE"
mkdir -p "$STAGE" "$OUT"

echo "==> 编译 Linux/amd64 二进制"
GO_BIN="${GO_BIN:-go}"
if ! command -v "$GO_BIN" >/dev/null 2>&1; then
  if [ -x "/c/Users/Administrator/WorkBuddy AI/tools_clean_tmp/go/bin/go.exe" ]; then
    GO_BIN="/c/Users/Administrator/WorkBuddy AI/tools_clean_tmp/go/bin/go.exe"
  else
    echo "Go not found. Set GO_BIN=/path/to/go" >&2; exit 1
  fi
fi
export CGO_ENABLED=0
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
for spec in \
  "console:./cmd/console" \
  "edge-gateway:./cmd/edge-gateway" \
  "goshield-demo:./sdk/goshield/cmd/demo" \
  "shield-sidecar:./cmd/shield-sidecar" \
  "geoip-check:./cmd/geoip-check"; do
  name="${spec%%:*}"; src="${spec#*:}"
  GOOS=linux GOARCH=amd64 "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$STAGE/bin/$name" "$src"
  chmod 755 "$STAGE/bin/$name"
  echo "    ok  bin/$name"
done
cp deploy/console.yaml deploy/edge.yaml deploy/geoip_cidr.csv deploy/geoip_city.csv "$STAGE/bin/"

echo "==> 编译 Java SDK (有 javac 时自动编译, 目标 Java 8)"
JAVAC="${JAVAC:-javac}"
if command -v "$JAVAC" >/dev/null 2>&1; then
  rm -rf sdk/java/target/classes
  mkdir -p sdk/java/target/classes
  if "$JAVAC" --release 8 -encoding UTF-8 -nowarn \
       -d sdk/java/target/classes sdk/java/src/main/java/com/gameshield/*.java 2>/dev/null; then
    echo "    ok  classes (--release 8)"
  elif "$JAVAC" -encoding UTF-8 -nowarn \
       -d sdk/java/target/classes sdk/java/src/main/java/com/gameshield/*.java 2>/dev/null; then
    echo "    ok  classes (默认版本)"
  else
    echo "    !! javac 编译失败, 沿用已有 classes (若有)"
  fi
else
  echo "    -- 未找到 javac, 沿用已有 classes (若有)"
fi

echo "==> 复制配置、Schema、源码与文档"
cp -r deploy cmd internal sdk mobile "$STAGE/"
cp README.md DEPLOY.md OPS.md go.mod go.sum build.sh package.sh package-sdk.sh \
   package-mobile.sh smoke-test.sh start-console.sh start-edge.sh "$STAGE/"
cp build.bat "$STAGE/" 2>/dev/null || true
chmod 755 "$STAGE"/*.sh "$STAGE"/bin/console "$STAGE"/bin/edge-gateway \
        "$STAGE"/bin/goshield-demo "$STAGE"/bin/shield-sidecar "$STAGE"/bin/geoip-check
rm -rf "$STAGE/.gotmp"

# Java SDK: 同时保留 classes 目录 (便于 java -cp sdk/java/target/classes) 与可执行 jar
if [ -d sdk/java/target/classes ]; then
  mkdir -p "$STAGE/sdk/java/target"
  python3 - <<'PY'
import os, zipfile
base = os.path.join(os.getcwd(), "sdk/java/target/classes")
out  = os.path.join(os.getcwd(), ".pkg-stage", os.environ["PKGNAME"], "sdk/java/target/gameshield-java-1.0.0.jar")
with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
    z.writestr("META-INF/MANIFEST.MF", "Manifest-Version: 1.0\nMain-Class: com.gameshield.IntegrationExample\n\n")
    for root, _, files in os.walk(base):
        for f in files:
            if f.endswith(".class"):
                p = os.path.join(root, f)
                z.write(p, os.path.relpath(p, base))
print("    ok  sdk/java/target/gameshield-java-1.0.0.jar (+ classes/)")
PY
fi

cat > "$STAGE/VERSION.txt" <<EOF
GameShield $VERSION
Build date: $(date '+%Y-%m-%d %H:%M:%S %Z')
Platform: linux/amd64 (static, CGO disabled)
Contents: console (主控+调度+控制台), edge-gateway (节点), goshield-demo, shield-sidecar, geoip-check (本地IP库自检)
Docs: DEPLOY.md (完整部署与验证手册), README.md
EOF

echo "==> 生成压缩包 (显式写入可执行位 755)"
# Windows/NTFS 不保存无扩展名文件的 POSIX 执行位，直接由 Python 写归档元数据
PKGDIR="$(cd "$(dirname "$STAGE")" && pwd)" ARCHIVE="$ARCHIVE" python3 - <<'PY'
import os, stat, tarfile, zipfile

base  = os.environ["PKGDIR"]
name  = os.path.basename(os.environ["ARCHIVE"])
root  = os.path.join(base, name)
bins  = {"console", "edge-gateway", "goshield-demo", "shield-sidecar", "geoip-check"}

def file_mode(path):
    rel = os.path.relpath(path, root).replace("\\", "/")
    if rel.startswith("bin/") and os.path.basename(rel) in bins:
        return 0o755
    if rel.endswith(".sh"):
        return 0o755
    return 0o644

files = []
for d, dirs, fs in os.walk(root):
    dirs.sort(); fs.sort()
    for f in fs:
        p = os.path.join(d, f)
        files.append((p, os.path.relpath(p, base).replace("\\", "/")))

with tarfile.open(os.environ["ARCHIVE"] + ".tar.gz", "w:gz") as t:
    for p, arc in files:
        ti = t.gettarinfo(p, arcname=arc)
        ti.mode = file_mode(p)
        if arc == name:
            ti.mode = 0o755
        with open(p, "rb") as fh:
            t.addfile(ti, fh)
print("    ok  " + name + ".tar.gz")

with zipfile.ZipFile(os.environ["ARCHIVE"] + ".zip", "w", zipfile.ZIP_DEFLATED) as z:
    for p, arc in files:
        zi = zipfile.ZipInfo(arc)
        zi.date_time = (2026, 11, 25, 0, 0, 0)
        zi.external_attr = file_mode(p) << 16
        zi.compress_type = zipfile.ZIP_DEFLATED
        with open(p, "rb") as fh:
            z.writestr(zi, fh.read())
print("    ok  " + name + ".zip")
PY

echo ""
echo "==> 完成"
ls -lh "$ARCHIVE".*
