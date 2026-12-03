package console

import (
	"errors"
	"net/http"

	"gameshield/internal/protocol"
	"gameshield/internal/store"
)

// handleLogin POST /api/auth/login
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readBody(r, &req); err != nil ||
		req.Username == "" || req.Password == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	token, err := s.auth.Login(r.Context(), req.Username, req.Password)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, ErrUnauthorized)
		return
	}
	writeOK(w, map[string]string{"token": token})
}

// handleListApps GET /api/apps
func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request) {
	apps, err := s.st.ListApps(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, apps)
}

// handleCreateApp POST /api/apps — 创建租户, 自动分配 AppKey/AppSecret/盐值。
func (s *Server) handleCreateApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name               string `json:"name"`
		NodeGroup          string `json:"node_group"`
		BandwidthQuotaMbps int    `json:"bandwidth_quota_mbps"`
		QPSQuota           int    `json:"qps_quota"`
	}
	if err := readBody(r, &req); err != nil || req.Name == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if req.NodeGroup == "" {
		req.NodeGroup = "auto" // 自动分组: 创建后由控制器按健康节点最优绑定
	}
	app := &store.App{
		Name:               req.Name,
		AppKey:             protocol.RandomHex(16), // 32字符全局唯一
		AppSecret:          protocol.RandomHex(32), // 64字符
		Salt:               protocol.RandomHex(16), // 独立加密盐值
		NodeGroup:          req.NodeGroup,
		BandwidthQuotaMbps: orDefault(req.BandwidthQuotaMbps, 100),
		QPSQuota:           orDefault(req.QPSQuota, 1000),
	}
	if err := s.st.CreateApp(r.Context(), app); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// 自动选择与绑定节点组
	if req.NodeGroup == "auto" {
		if b, bErr := s.st.AutoBindGroup(r.Context(), app.ID, int(s.cfg.NodeOfflineAfter.Seconds())); bErr == nil {
			app.NodeGroup = b.NodeGroup
		}
	}
	writeOK(w, app)
}

// handleRotateSecret POST /api/apps/{id}/rotate — 双密钥平滑轮换。
func (s *Server) handleRotateSecret(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	newSecret := protocol.RandomHex(32)
	if err := s.st.RotateSecret(r.Context(), id, newSecret); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, map[string]string{"new_secret": newSecret})
}

// handleAppStatus POST /api/apps/{id}/status
func (s *Server) handleAppStatus(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := readBody(r, &req); err != nil ||
		(req.Status != "active" && req.Status != "suspended") {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.SetAppStatus(r.Context(), id, req.Status); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// handleDeleteApp DELETE /api/apps/{id}
func (s *Server) handleDeleteApp(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.DeleteApp(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

func orDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}
