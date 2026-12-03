#!/usr/bin/env bash
# GameShield 端到端验证脚本 —— 每一步输出详细日志, 结果写入控制台「接口调用日志」可查。
# 前置: MySQL 已导入 schema.sql, console 已启动。
# 用法: CONSOLE=http://127.0.0.1:8080 ADMIN=admin PASS='admin@2026' ./smoke-test.sh
set -uo pipefail

CONSOLE="${CONSOLE:-http://127.0.0.1:8080}"
ADMIN="${ADMIN:-admin}"
PASS="${PASS:-admin@2026}"
STEP=0
PASS_CNT=0
FAIL_CNT=0

C_RESET='\033[0m'; C_GREEN='\033[32m'; C_RED='\033[31m'; C_BLUE='\033[34m'; C_YELLOW='\033[33m'
step() { STEP=$((STEP+1)); echo ""; echo -e "${C_BLUE}=== STEP $STEP: $1 ===${C_RESET}"; }
ok()   { PASS_CNT=$((PASS_CNT+1)); echo -e "${C_GREEN}  [OK] $1${C_RESET}"; }
fail() { FAIL_CNT=$((FAIL_CNT+1)); echo -e "${C_RED}  [FAIL] $1${C_RESET}"; }
info() { echo -e "${C_YELLOW}  [INFO] $1${C_RESET}"; }

# HTTP 请求封装: api <method> <path> [body] [token] -> 输出 body
api() {
  local method="$1" path="$2" body="${3:-}" token="${4:-}"
  local args=(-s -w '\n%{http_code}' -X "$method" "$CONSOLE$path")
  [ -n "$body" ] && args+=(-H 'Content-Type: application/json' -d "$body")
  [ -n "$token" ] && args+=(-H "Authorization: Bearer $token")
  curl "${args[@]}" 2>/dev/null
}

# 抽取状态码和响应体
call() {
  local method="$1" path="$2" body="${3:-}" token="${4:-}" label="$5"
  local raw
  raw=$(api "$method" "$path" "$body" "$token")
  local code="${raw##*$'\n'}"
  local resp="${raw%$'\n'*}"
  echo "  >> $method $path"
  echo "  << HTTP $code  $(echo "$resp" | head -c 300)"
  if [ "$code" = "200" ]; then ok "$label (HTTP 200)"; else fail "$label -> HTTP $code"; fi
  echo "$resp"
}

echo "============================================================"
echo " GameShield 端到端验证  console=$CONSOLE"
echo " 所有调用会自动记入「接口调用日志」, 控制台可见"
echo "============================================================"

step "健康检查"
HEALTH=$(call GET /health '' '' '健康检查')
echo "$HEALTH" | grep -q '"status":"ok"' && ok "数据库连通" || fail "数据库异常"

step "管理员登录"
LOGIN=$(call POST /api/auth/login "{\"username\":\"$ADMIN\",\"password\":\"$PASS\"}" '' '登录')
TOKEN=$(echo "$LOGIN" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
if [ -n "$TOKEN" ]; then ok "取得 token: ${TOKEN:0:12}..."; else fail "未取得 token"; info "检查 ADMIN/PASS 是否正确"; fi

step "查询 APP 租户列表"
call GET /api/apps '' "$TOKEN" 'APP 列表' >/dev/null

step "创建测试 APP"
APP=$(call POST /api/apps '{"name":"smoke-test-app","node_group":"default"}' "$TOKEN" '创建 APP')
APP_KEY=$(echo "$APP" | sed -n 's/.*"app_key":"\([^"]*\)".*/\1/p')
APP_SECRET=$(echo "$APP" | sed -n 's/.*"app_secret":"\([^"]*\)".*/\1/p')
APP_ID=$(echo "$APP" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
[ -n "$APP_KEY" ] && ok "AppKey=$APP_KEY" || fail "创建 APP 失败"
info "AppSecret 已生成 (仅创建时显示一次, 请妥善保管)"

step "创建测试节点"
NODE=$(call POST /api/nodes '{"name":"smoke-node","public_ip":"127.0.0.1","tcp_port":19001,"udp_port":19002,"country":"CN","node_group":"default"}' "$TOKEN" '创建节点')
NODE_ID=$(echo "$NODE" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
[ -n "$NODE_ID" ] && ok "NodeID=$NODE_ID" || fail "创建节点失败"
info "真实部署时需在 edge.yaml 填 node_id=$NODE_ID 并启动 edge-gateway 上报心跳"

step "创建转发规则"
if [ -n "$APP_ID" ]; then
  call POST /api/rules "{\"app_id\":$APP_ID,\"service_id\":\"login\",\"protocol\":\"tcp\",\"listen_port\":17777,\"origin_ip\":\"127.0.0.1\",\"origin_port\":17555,\"passthrough_mode\":\"proxy_protocol_v2\"}" "$TOKEN" '创建转发规则' >/dev/null
else
  fail "跳过: 无 APP_ID"
fi

step "创建 GA 入口 (手动 IP)"
if [ -n "$NODE_ID" ]; then
  call POST /api/ga/endpoints "{\"name\":\"smoke-ga\",\"public_ip\":\"203.0.113.1\",\"region\":\"test\",\"country\":\"CN\",\"tcp_port\":19001,\"udp_port\":19002,\"backend_node_id\":$NODE_ID,\"node_group\":\"default\",\"weight\":100}" "$TOKEN" '创建 GA 入口' >/dev/null
else
  fail "跳过: 无 NODE_ID"
fi

step "调度 API (SDK 调用路径)"
if [ -n "$APP_KEY" ] && [ -n "$APP_SECRET" ]; then
  TS=$(date +%s)
  NONCE=$(head -c 8 /dev/urandom | od -An -tx1 | tr -d ' \n')
  SIG=$(printf '%s|%s|%s' "$APP_KEY" "$TS" "$NONCE" | openssl dgst -sha256 -hmac "$APP_SECRET" | awk '{print $2}')
  SCHED=$(call GET "/api/schedule?app_key=$APP_KEY&ts=$TS&nonce=$NONCE&sig=$SIG" '' '' '调度请求')
  echo "$SCHED" | grep -q '"nodes"' && ok "返回节点列表" || info "暂无健康节点 (节点未启动心跳时属正常)"
else
  fail "跳过: 无 AppKey/Secret"
fi

step "查询链路日志"
call GET /api/logs/requests?limit=5 '' "$TOKEN" '链路日志查询' >/dev/null

step "查询接口调用日志 (本次所有调用都应在此)"
sleep 2
API_LOGS=$(call GET /api/logs/api?limit=10 '' "$TOKEN" '接口调用日志查询')
echo "$API_LOGS" | grep -q '/api/apps' && ok "已记录 APP 接口调用" || fail "接口调用日志未记录"
echo "$API_LOGS" | grep -q '/api/schedule' && ok "已记录调度接口调用" || fail "调度接口日志未记录"

step "接口调用统计"
call GET /api/logs/api/stats?minutes=10 '' "$TOKEN" '接口统计' >/dev/null

step "清理测试数据 (可选)"
info "测试 APP ID=$APP_ID, 节点 ID=$NODE_ID; 如需清理可在控制台删除"

echo ""
echo "============================================================"
echo -e " 验证完成: ${C_GREEN}通过 $PASS_CNT${C_RESET} / ${C_RED}失败 $FAIL_CNT${C_RESET}"
echo " 打开控制台 -> 「接口调用日志」页, 可看到本次每次调用的详情"
echo "============================================================"
[ "$FAIL_CNT" -eq 0 ]
