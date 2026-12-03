#!/usr/bin/env bash
# GameShield Java 集成验证一键运行
#
# 用法:
#   ./sdk/java/run.sh <AppKey> <AppSecret> [SchedulerURL] [SidecarPath] [ServiceID] [LocalPort]
#   ./sdk/java/run.sh 2ffd5306f7 ef6811f8... http://127.0.0.1:8080
#
# 自动完成:
#   1) 切到发行包根目录 (保证 bin/ 相对路径可用)
#   2) 优先用 jar, 没有 jar 就用 classes
#   3) Linux 下自动把 bin/shield-sidecar.exe 换成 bin/shield-sidecar
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

JAR="sdk/java/target/gameshield-java-1.0.0.jar"
CLS="sdk/java/target/classes"
MAIN="com.gameshield.IntegrationExample"

if ! command -v java >/dev/null 2>&1; then
  echo "未找到 java, 请先安装 JRE 8+" >&2
  exit 1
fi

# 默认 sidecar: 按平台自动选择, 让用户不必记 .exe 后缀
DEFAULT_SIDECAR="bin/shield-sidecar"
if [ -f "bin/shield-sidecar.exe" ] && [ ! -f "bin/shield-sidecar" ]; then
  DEFAULT_SIDECAR="bin/shield-sidecar.exe"
fi

# 若用户没传第 4 个参数, 补上探测到的 sidecar 路径
ARGS=("$@")
if [ "${#ARGS[@]}" -eq 3 ]; then
  ARGS+=("$DEFAULT_SIDECAR")
fi

echo "[INFO] 工作目录: $ROOT"
echo "[INFO] sidecar: $DEFAULT_SIDECAR"

if [ -f "$JAR" ]; then
  exec java ${JAVA_OPTS:-} -jar "$JAR" "${ARGS[@]}"
elif [ -d "$CLS" ]; then
  exec java ${JAVA_OPTS:-} -cp "$CLS" "$MAIN" "${ARGS[@]}"
else
  echo "找不到 $JAR 或 $CLS, 请确认在发行包根目录下运行 (能看到 bin/ 与 sdk/)" >&2
  exit 1
fi
