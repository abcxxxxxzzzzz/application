package console

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	"gameshield/internal/gateway"
	"gameshield/internal/store"
)

// handleSchedule GET /api/schedule — SDK 调度接口 (仅下发心跳新鲜的可用节点)。
func (s *Server) handleSchedule(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	appKey := q.Get("app_key")
	ts := parseInt64(q.Get("ts"))
	nonce := q.Get("nonce")
	sig := q.Get("sig")
	if appKey == "" || ts == 0 || nonce == "" || sig == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	clientIP := q.Get("ip")
	if clientIP == "" {
		clientIP, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	appID, err := s.scheduler.verifyScheduleReq(r.Context(), appKey, sig, ts, nonce)
	if err != nil {
		s.logger.Warn("schedule: rejected", "app", appKey, "ip", clientIP, "reason", err.Error())
		writeErr(w, http.StatusForbidden, ErrForbidden)
		return
	}
	// 来源城市 -> 省份 -> 大区 (中国用户为主, 本地 CIDR 表优先, 未命中再查映射表)
	province, country := "", ""
	if s.geo != nil {
		loc := s.geo.Lookup(r.Context(), clientIP)
		province, country = loc.Province, loc.Country
		if province == "" && loc.City != "" {
			province = s.st.ProvinceForCity(r.Context(), loc.City)
		}
	}
	signed, err := s.scheduler.Schedule(r.Context(), clientIP, appID, province, country)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Schedule-Signature", signed.Signature)
	w.Header().Set("X-Schedule-Pubkey", signed.PublicKey)
	_, _ = w.Write(signed.Payload)
}

// handleSchedulePubkey GET /api/schedule/pubkey — 返回调度响应验签公钥,
// 供 Go/Java 客户端在启动时获取并固定为 SchedulePubKey。
func (s *Server) handleSchedulePubkey(w http.ResponseWriter, _ *http.Request) {
	writeOK(w, map[string]string{"public_key": s.scheduler.PublicKeyHex()})
}

// handleInternalRoutes GET /internal/routes — 节点拉取路由表 + 密钥 + 策略包。
func (s *Server) handleInternalRoutes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	secretsRows, err := s.st.SecretsMap(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	keyToAppID := map[string]int64{}
	for _, a := range apps {
		keyToAppID[a.AppKey] = a.ID
	}
	rules, err := s.st.ListRules(ctx, 0, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	payload := gateway.RoutesPayload{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Routes:    map[string]gateway.Route{},
		Secrets:   []gateway.SecretEntry{},
	}
	for _, a := range apps {
		payload.Secrets = append(payload.Secrets, gateway.SecretEntry{
			AppID: a.ID, AppKey: a.AppKey,
			Secret: secretsRows[a.AppKey], Prev: secretsRows[a.AppKey+"#prev"],
		})
	}
	for _, rule := range rules {
		payload.Routes[rule.AppKey+"/"+rule.ServiceID] = gateway.Route{
			AppID: rule.AppID, AppKey: rule.AppKey, ServiceID: rule.ServiceID,
			Protocol: rule.Protocol, OriginIP: rule.OriginIP, OriginPort: rule.OriginPort,
			PassthroughMode: rule.PassthroughMode,
		}
	}

	// ---- 策略包 ----
	blacklist, err := s.st.ListBlacklist(ctx, 1000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, b := range blacklist {
		if !b.Enabled {
			continue
		}
		expire := time.Time{}
		if b.ExpiresAt != "" {
			if t, err := time.ParseInLocation("2006-01-02 15:04:05", b.ExpiresAt, time.Local); err == nil {
				expire = t
			}
		}
		payload.Policies.Blacklist = append(payload.Policies.Blacklist, gateway.BlacklistEntry{
			IPCIDR: b.IPCIDR, AppID: b.AppID, Reason: b.Reason, Expire: expire,
		})
	}
	countryACL, err := s.st.ListCountryACL(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, p := range countryACL {
		if !p.Enabled {
			continue
		}
		payload.Policies.CountryACL = append(payload.Policies.CountryACL, gateway.CountryRule{
			AppID: p.AppID, ServiceID: p.ServiceID, Mode: p.Mode,
			Countries: splitCountries(p.Countries),
		})
	}
	ccPolicies, err := s.st.ListCCPolicies(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, p := range ccPolicies {
		if !p.Enabled {
			continue
		}
		payload.Policies.CCPolicies = append(payload.Policies.CCPolicies, gateway.CCRule{
			AppID: p.AppID, ServiceID: p.ServiceID, WindowSec: p.WindowSec,
			MaxRequests: p.MaxRequests, Action: p.Action, BanMinutes: p.BanMinutes,
		})
	}
	writeOK(w, payload)
}

// splitCountries 拆分国家代码。
func splitCountries(s string) []string {
	out := []string{}
	for _, c := range splitComma(s) {
		if c := trimSpace(c); c != "" {
			out = append(out, upper(c))
		}
	}
	return out
}

// handleInternalReport POST /internal/report — 统计上报。
func (s *Server) handleInternalReport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NodeID int64                      `json:"node_id"`
		Stats  map[string]json.RawMessage `json:"stats"`
	}
	if err := readBody(r, &req); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	for appIDStr, raw := range req.Stats {
		var d gateway.StatDelta
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		appID, err := strconv.ParseInt(appIDStr, 10, 64)
		if err != nil {
			continue
		}
		_ = s.st.InsertStat(r.Context(), &store.TrafficStat{
			NodeID: req.NodeID, AppID: appID,
			Connections: d.Active, NewConns: d.NewConns,
			BytesIn: d.BytesIn, BytesOut: d.BytesOut, BlockedCount: d.Blocked,
		})
	}
	writeOK(w, nil)
}

// handleHeartbeat POST /internal/node/heartbeat — 节点可用性上报。
func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	var h struct {
		NodeID      int64 `json:"node_id"`
		Connections int   `json:"connections"`
		NewConns    int64 `json:"new_conns"`
		RPS         int   `json:"rps"`
		CPUPct      int   `json:"cpu_pct"`
		MemPct      int   `json:"mem_pct"`
		LatencyMS   int   `json:"latency_ms"`
		Blocked     int   `json:"blocked"`
	}
	if err := readBody(r, &h); err != nil || h.NodeID == 0 {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	load := h.CPUPct
	if load < h.MemPct {
		load = h.MemPct
	}
	if load < h.RPS/10 {
		load = h.RPS / 10
	}
	if load > 100 {
		load = 100
	}
	if err := s.st.Heartbeat(r.Context(), h.NodeID, load, h.Connections, int(h.NewConns),
		h.RPS, h.CPUPct, h.MemPct, h.LatencyMS, h.Blocked); err != nil {
		if err == store.ErrNotFound {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, map[string]any{"server_time": time.Now().Unix()})
}

// handleViolation POST /internal/violations — 网关违规上报 (安全事件 + 自动封禁)。
func (s *Server) handleViolation(w http.ResponseWriter, r *http.Request) {
	var v gateway.Violation
	if err := readBody(r, &v); err != nil || v.IP == "" || v.Type == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	ctx := r.Context()
	_ = s.st.InsertEvent(ctx, &store.SecurityEvent{
		AppID: v.AppID, NodeID: v.NodeID, SrcIP: v.IP,
		EventType: v.Type, Detail: v.Detail,
	})
	// 安全类异常触发全局通知 (5 分钟内同类去重)
	switch v.Type {
	case "bad_signature", "replay":
		s.alert("warning", "signature", "检测到签名异常请求",
			"来源 IP "+v.IP+"，类型 "+v.Type+"："+v.Detail, v.AppID, v.NodeID)
	case "cc":
		s.alert("warning", "cc_ban", "CC 攻击封禁",
			"来源 IP "+v.IP+" 触发限流封禁："+v.Detail, v.AppID, v.NodeID)
	case "country":
		s.alert("info", "country_deny", "国家 ACL 拦截",
			"来源 IP "+v.IP+"："+v.Detail, v.AppID, v.NodeID)
	}
	if v.Ban {
		minutes := v.Minutes
		if minutes <= 0 {
			minutes = 60
		}
		expire := time.Now().Add(time.Duration(minutes) * time.Minute)
		_ = s.st.AddBlacklist(ctx, &store.IPBlacklist{
			IPCIDR: v.IP, AppID: v.AppID, Reason: storeReason(v.Type),
			Detail: v.Detail, SourceNode: v.NodeID,
		}, expire)
	}
	writeOK(w, nil)
}

func storeReason(t string) string {
	switch t {
	case "cc":
		return "cc"
	case "country":
		return "country"
	case "bad_signature":
		return "bad_signature"
	case "replay":
		return "replay"
	case "flood":
		return "flood"
	default:
		return "scan"
	}
}

// handleLogsUpload POST /internal/logs — 批量链路日志入库。
func (s *Server) handleLogsUpload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NodeID int64              `json:"node_id"`
		Logs   []store.RequestLog `json:"logs"`
	}
	if err := readBody(r, &req); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var saved, failed int
	for _, l := range req.Logs {
		l.NodeID = req.NodeID
		if err := s.st.InsertRequestLog(r.Context(), &l); err == nil {
			saved++
		}
		if l.Status == "upstream_failed" {
			failed++
		}
	}
	if failed > 0 {
		s.alert("warning", "upstream_failed", "回源失败",
			fmt.Sprintf("节点 #%d 本次上报 %d 条链路日志，其中回源失败 %d 条",
				req.NodeID, len(req.Logs), failed), 0, req.NodeID)
	}
	writeOK(w, map[string]int{"saved": saved})
}
