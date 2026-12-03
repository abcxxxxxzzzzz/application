package console

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"gameshield/internal/store"
)

// handleAppMetrics GET /api/monitor/app?app_id=&minutes= — 租户监控全景。
func (s *Server) handleAppMetrics(w http.ResponseWriter, r *http.Request) {
	appID, err := strconv.ParseInt(r.URL.Query().Get("app_id"), 10, 64)
	if err != nil || appID <= 0 {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	minutes, _ := strconv.Atoi(r.URL.Query().Get("minutes"))
	if minutes <= 0 {
		minutes = 10
	}
	if minutes > 10080 { // 7 天
		minutes = 10080
	}
	m, err := s.st.GetAppMetrics(r.Context(), appID, minutes)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, m)
}

// handleListGroups GET /api/groups — 自动聚合的节点分组。
func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	sec := int(s.cfg.NodeOfflineAfter.Seconds())
	groups, err := s.st.ListGroups(r.Context(), sec)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, groups)
}

// handleAutoBind POST /api/groups/bind — 为 APP 自动选择最优分组。
func (s *Server) handleAutoBind(w http.ResponseWriter, r *http.Request) {
	appID, err := strconv.ParseInt(r.URL.Query().Get("app_id"), 10, 64)
	if err != nil || appID <= 0 {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	sec := int(s.cfg.NodeOfflineAfter.Seconds())
	b, err := s.st.AutoBindGroup(r.Context(), appID, sec)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, b)
}

// handleAutoBindAll POST /api/groups/bind-all — 批量自动绑定所有活跃 APP。
func (s *Server) handleAutoBindAll(w http.ResponseWriter, r *http.Request) {
	sec := int(s.cfg.NodeOfflineAfter.Seconds())
	out, err := s.st.AutoBindAllGroups(r.Context(), sec)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, out)
}

// handleTerminalHeartbeat POST /internal/terminal — SDK 终端注册/心跳。
func (s *Server) handleTerminalHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AppKey     string `json:"app_key"`
		TerminalID string `json:"terminal_id"`
		ClientType string `json:"client_type"`
		IP         string `json:"ip"`
		Country    string `json:"country"`
		Version    string `json:"version"`
	}
	if err := readBody(r, &req); err != nil || req.AppKey == "" || req.TerminalID == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	appID, _, err := s.st.AppIDByKey(r.Context(), req.AppKey)
	if err != nil {
		writeErr(w, http.StatusForbidden, ErrForbidden)
		return
	}
	if req.Country == "" {
		req.Country = "ZZ"
	}
	if req.ClientType == "" {
		req.ClientType = "unknown"
	}
	if err := s.st.RegisterTerminal(r.Context(), appID, req.TerminalID,
		req.ClientType, req.IP, req.Country, req.Version); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, map[string]any{"server_time": time.Now().Unix(), "app_id": appID})
}

// AutoBindGroupsOnStart 启动时为尚未绑定的 APP 自动选择分组。
func (s *Server) AutoBindGroupsOnStart(ctx context.Context) (int, error) {
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		return 0, err
	}
	sec := int(s.cfg.NodeOfflineAfter.Seconds())
	bound := 0
	for _, a := range apps {
		b, err := s.st.GetGroupBinding(ctx, a.ID)
		if err != nil || b != nil {
			continue
		}
		if _, err := s.st.AutoBindGroup(ctx, a.ID, sec); err == nil {
			bound++
		}
	}
	return bound, nil
}

// handleAppMetricsOverview GET /api/monitor/apps — 所有 APP 的实时概览。
func (s *Server) handleAppMetricsOverview(w http.ResponseWriter, r *http.Request) {
	minutes, _ := strconv.Atoi(r.URL.Query().Get("minutes"))
	if minutes <= 0 {
		minutes = 10
	}
	if minutes > 10080 { // 7 天
		minutes = 10080
	}
	apps, err := s.st.ListApps(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	type overview struct {
		store.App
		Metrics *store.AppMetrics `json:"metrics"`
	}
	out := make([]overview, 0, len(apps))
	for _, a := range apps {
		m, err := s.st.GetAppMetrics(r.Context(), a.ID, minutes)
		if err != nil {
			continue
		}
		out = append(out, overview{App: a, Metrics: m})
	}
	writeOK(w, out)
}
