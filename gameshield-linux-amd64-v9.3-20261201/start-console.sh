#!/usr/bin/env bash
# 启动控制中心（主控 + 调度中心 + 控制台），前端已内嵌进二进制
# 启动前做几项检查，避免"起不来但看不出原因"。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

CONF="deploy/console.yaml"
FAIL=0

say()  { printf '%s\n' "$*"; }
ok()   { printf '  [OK]   %s\n' "$*"; }
warn() { printf '  [WARN] %s\n' "$*"; }
err()  { printf '  [FAIL] %s\n' "$*"; FAIL=1; }

say "==> 启动前检查"

# 1) 二进制与配置
if [ -x "./bin/console" ]; then ok "bin/console 可执行"; else err "bin/console 不存在或没有执行权限（chmod +x bin/console）"; fi
if [ -f "$CONF" ]; then ok "配置 $CONF 存在"; else err "缺少 $CONF"; fi

# 2) MySQL 连通性（从 dsn 里取 host:port）
DSN="$(grep -E '^[[:space:]]*dsn:' "$CONF" 2>/dev/null | head -1 | sed -E 's/^[[:space:]]*dsn:[[:space:]]*"?([^"]*)"?.*/\1/' || true)"
if [ -z "$DSN" ]; then
  err "console.yaml 里没有 mysql.dsn"
elif printf '%s' "$DSN" | grep -q 'tcp('; then
  HOSTPORT="$(printf '%s' "$DSN" | sed -E 's/.*tcp\(([^)]*)\).*/\1/')"
  HOST="${HOSTPORT%%:*}"
  PORT="${HOSTPORT##*:}"
  if [ "$PORT" = "$HOSTPORT" ]; then PORT=3306; fi
  if timeout 3 bash -c "echo > /dev/tcp/$HOST/$PORT" 2>/dev/null; then
    ok "MySQL 可连接 $HOST:$PORT"
  else
    err "MySQL 连不上 $HOST:$PORT"
    say "         排查: systemctl status mysql | docker ps | grep mysql"
    say "         首次部署: mysql -u root -p -e 'CREATE DATABASE gameshield DEFAULT CHARSET utf8mb4'"
    say "                   mysql -u root -p gameshield < deploy/schema.sql"
  fi
else
  warn "dsn 使用 unix socket，跳过 TCP 检查"
fi

# 3) 关键配置项
if grep -q 'change-me-node-token' "$CONF" 2>/dev/null; then
  warn "node_token 还是默认值，节点接入前请改成随机串（并与节点 edge.yaml 保持一致）"
fi
if grep -qE '^[[:space:]]*scheduler_private_key:[[:space:]]*""' "$CONF" 2>/dev/null; then
  warn "scheduler_private_key 为空：每次重启都会重新生成，客户端固定公钥会失效（建议填 64 位 hex）"
fi
LISTEN="$(grep -E '^[[:space:]]*listen_addr:' "$CONF" 2>/dev/null | head -1 | sed -E 's/.*"([^"]*)".*/\1/' || true)"
if [ -z "$LISTEN" ]; then LISTEN=":8080"; fi
if command -v ss >/dev/null 2>&1 && ss -lnt 2>/dev/null | grep -q "${LISTEN#:}"; then
  warn "端口 ${LISTEN} 已被占用（可能是上一次没退出的 console）"
fi

if [ "$FAIL" -ne 0 ]; then
  say ""
  say "检查未通过，已中止启动。修好后重试：./start-console.sh"
  exit 1
fi

say ""
say "==> 启动控制台（默认账号 admin / admin@2026，首次登录后请立即修改）"
say "    监听 ${LISTEN}  ·  健康检查 http://127.0.0.1${LISTEN}/health"
say ""
exec ./bin/console -c "$CONF" "$@"
