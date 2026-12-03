#!/usr/bin/env bash
# 启动边缘节点网关（每台节点服务器各执行一份）
# 启动前检查配置与到控制中心的连通性，避免"节点一直离线但看不出原因"。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

CONF="deploy/edge.yaml"
FAIL=0

say()  { printf '%s\n' "$*"; }
ok()   { printf '  [OK]   %s\n' "$*"; }
warn() { printf '  [WARN] %s\n' "$*"; }
err()  { printf '  [FAIL] %s\n' "$*"; FAIL=1; }

say "==> 节点启动前检查"

if [ -x "./bin/edge-gateway" ]; then ok "bin/edge-gateway 可执行"; else err "bin/edge-gateway 不存在或没有执行权限"; fi
if [ -f "$CONF" ]; then ok "配置 $CONF 存在"; else err "缺少 $CONF"; fi

get() { grep -E "^[[:space:]]*$1:" "$CONF" 2>/dev/null | head -1 | sed -E 's/^[^:]*:[[:space:]]*"?([^"]*)"?.*/\1/' || true; }

NODE_ID="$(get node_id)"
CONSOLE_URL="$(get console_url)"
KCP_KEY="$(get kcp_key)"
NODE_TOKEN="$(get node_token)"
# enable_udp 缺省为 true（不写这行就是启用）
ENABLE_UDP="$(get enable_udp)"
if [ -z "$ENABLE_UDP" ]; then ENABLE_UDP="true"; fi

if [ -z "$NODE_ID" ]; then NODE_ID="0"; fi
if [ "$NODE_ID" = "0" ] || [ -z "$NODE_ID" ]; then
  err "node_id 未填写：先在控制台「节点集群」新增节点，把返回的 ID 填到这里"
else
  ok "node_id = $NODE_ID"
fi

if [ -z "$NODE_TOKEN" ] || [ "$NODE_TOKEN" = "change-me-node-token" ]; then
  err "node_token 未配置或仍是占位值（deploy/edge.yaml），必须等于控制中心 deploy/console.yaml 的 node_token"
else
  ok "node_token 已配置"
fi

if [ "$ENABLE_UDP" = "false" ]; then
  ok "enable_udp=false（仅 TCP 隧道，不校验 kcp_key）"
  if [ -n "$KCP_KEY" ] && [ "$KCP_KEY" != "change-me-kcp-key" ]; then
    warn "已关闭 UDP，kcp_key 不再使用，可以留空"
  fi
elif [ -z "$KCP_KEY" ] || [ "$KCP_KEY" = "change-me-kcp-key" ]; then
  err "kcp_key 未配置或仍是占位值（在 deploy/edge.yaml 的 kcp_key，不是 console.yaml）"
  say "         生成一个:  openssl rand -hex 16"
  say "         然后填到:  deploy/edge.yaml  kcp_key: \"<生成的值>\""
  say "         所有节点必须填同一个值; 客户端 SDK 也要传同样的 key:"
  say "           Go:     goshield.WithKCPKey(\"<同一个值>\")"
  say "           Java:   new GameShieldClient.Options().kcpKey(\"<同一个值>\")"
  say "           sidecar: -kcp-key <同一个值>"
  say "         只用 TCP 隧道的话, 把 deploy/edge.yaml 的 enable_udp 改成 false 即可跳过这一项"
else
  ok "kcp_key 已配置 (${#KCP_KEY} 字符)"
fi

if [ -z "$CONSOLE_URL" ]; then
  err "console_url 未填写，例如 http://1.2.3.4:8080"
else
  HOSTPORT="${CONSOLE_URL#*://}"
  HOSTPORT="${HOSTPORT%%/*}"
  HOST="${HOSTPORT%%:*}"
  PORT="${HOSTPORT##*:}"
  if [ "$PORT" = "$HOSTPORT" ]; then PORT=80; fi
  if timeout 3 bash -c "echo > /dev/tcp/$HOST/$PORT" 2>/dev/null; then
    ok "控制中心可连接 $HOST:$PORT"
  else
    err "控制中心连不上 $HOST:$PORT（检查安全组/防火墙是否放行，以及 console 是否已启动）"
  fi
fi

if [ "$FAIL" -ne 0 ]; then
  say ""
  say "检查未通过，已中止启动。修好 deploy/edge.yaml 后重试：./start-edge.sh"
  exit 1
fi

say ""
say "==> 检查通过，启动节点网关"
say "    启动后 10 秒内到控制台「节点集群」确认该节点 Alive 为绿色（30s 一次心跳）"
say "    若一直显示离线：核对 node_id 是否在控制台存在、node_token 是否与 console.yaml 一致"
say "    还要记得在线路组详情里点「归组」，把节点归入 APP 绑定的线路组，否则调度不会下发它"
say ""
exec ./bin/edge-gateway -c "$CONF" "$@"
