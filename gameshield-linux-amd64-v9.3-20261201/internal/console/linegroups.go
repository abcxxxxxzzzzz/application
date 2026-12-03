package console

import (
	"errors"
	"net/http"
	"strconv"

	"gameshield/internal/store"
)

// handleListLineGroups GET /api/line-groups — 全部线路组 + 节点数 + 独占状态。
func (s *Server) handleListLineGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.st.ListLineGroups(r.Context(), int(s.cfg.NodeOfflineAfter.Seconds()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, groups)
}

// handleAppGroup GET /api/apps/{id}/group — 查询 APP 独占绑定的线路组。
func (s *Server) handleAppGroup(w http.ResponseWriter, r *http.Request) {
	appID, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	g, err := s.st.GroupByApp(r.Context(), appID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, g)
}

// handleBindGroup POST /api/apps/{id}/group — 独占绑定线路组。
func (s *Server) handleBindGroup(w http.ResponseWriter, r *http.Request) {
	appID, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var req struct {
		GroupID int64 `json:"group_id"`
	}
	if err := readBody(r, &req); err != nil || req.GroupID <= 0 {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	g, err := s.st.BindLineGroup(r.Context(), appID, req.GroupID)
	if err != nil {
		if errors.Is(err, store.ErrGroupTaken) {
			writeErr(w, http.StatusConflict, err)
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, g)
}

// handleUnbindGroup POST /api/apps/{id}/unbind-group
func (s *Server) handleUnbindGroup(w http.ResponseWriter, r *http.Request) {
	appID, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.UnbindLineGroup(r.Context(), appID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// handleCreateGroup POST /api/line-groups
func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	var g store.LineGroup
	if err := readBody(r, &g); err != nil || g.Name == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.CreateLineGroup(r.Context(), &g); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, g)
}

// handleUpdateGroup PUT /api/line-groups/{id} — 修改覆盖大区与说明。
func (s *Server) handleUpdateGroup(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var g store.LineGroup
	if err := readBody(r, &g); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	g.ID = id
	if err := s.st.UpdateLineGroup(r.Context(), &g); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// handleDeleteGroup DELETE /api/line-groups/{id} — 仅允许删除空闲线路组。
func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.DeleteLineGroup(r.Context(), id); err != nil {
		switch {
		case errors.Is(err, store.ErrGroupTaken):
			writeErr(w, http.StatusConflict, err)
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, http.StatusNotFound, err)
		default:
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeOK(w, nil)
}

// handleProvinceForCity GET /api/geo/province?city=
func (s *Server) handleProvinceForCity(w http.ResponseWriter, r *http.Request) {
	city := r.URL.Query().Get("city")
	if city == "" {
		writeOK(w, map[string]string{"province": ""})
		return
	}
	writeOK(w, map[string]string{"province": s.st.ProvinceForCity(r.Context(), city)})
}

// handleSchedulePreview GET /api/schedule/preview?app_id=&province=&ip=
// 返回完整路由决策链路: 大区 / 线路组 / 策略 / 候选节点(含角色与优先级)。
func (s *Server) handleSchedulePreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	appID, _ := strconv.ParseInt(q.Get("app_id"), 10, 64)
	province := q.Get("province")
	clientIP := q.Get("ip")
	country := q.Get("country")
	// 传 ip 时按真实解析链路走一遍 (城市 -> 省份)
	if clientIP != "" && s.geo != nil {
		loc := s.geo.Lookup(r.Context(), clientIP)
		if country == "" {
			country = loc.Country
		}
		if province == "" {
			province = loc.Province
			if province == "" && loc.City != "" {
				province = s.st.ProvinceForCity(r.Context(), loc.City)
			}
		}
	}
	plan, err := s.st.ResolveRoute(r.Context(), appID, province, country,
		int(s.cfg.NodeOfflineAfter.Seconds()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, plan)
}

// handleSetGroupRoute POST /api/line-groups/{id}/route
// 设置线路组的主用 GA 入口与备用节点 (0 = 清除)。
func (s *Server) handleSetGroupRoute(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var req struct {
		GAEndpointID int64 `json:"ga_endpoint_id"`
		BackupNodeID int64 `json:"backup_node_id"`
	}
	if err := readBody(r, &req); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.SetLineGroupRoute(r.Context(), id, req.GAEndpointID, req.BackupNodeID); err != nil {
		switch {
		case errors.Is(err, store.ErrGATaken), errors.Is(err, store.ErrBackupTaken):
			writeErr(w, http.StatusConflict, err)
		case errors.Is(err, store.ErrGAGroupMismatch):
			writeErr(w, http.StatusUnprocessableEntity, err)
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, http.StatusNotFound, err)
		default:
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	g, err := s.st.LineGroupByID(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, g)
}

// handleAttachNode POST /api/nodes/{id}/group — 把节点归入指定线路组。
func (s *Server) handleAttachNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var req struct {
		NodeGroup string `json:"node_group"`
	}
	if err := readBody(r, &req); err != nil || req.NodeGroup == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.AttachNodeToGroup(r.Context(), id, req.NodeGroup); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// handleAreas GET /api/areas — 大区及其覆盖省份 (控制台下拉与说明用)。
// handleAreas GET /api/areas — 大区清单 (首项为「默认」兜底)。
func (s *Server) handleAreas(w http.ResponseWriter, _ *http.Request) {
	out := make([]map[string]any, 0, len(store.AllAreas)+1)
	out = append(out, map[string]any{
		"area": store.AreaDefault, "provinces": []string{},
		"desc": "不限大区，来源大区无专属节点时兜底使用",
	})
	for _, a := range store.AllAreas {
		out = append(out, map[string]any{"area": a, "provinces": store.ProvincesOfArea(a)})
	}
	writeOK(w, out)
}

// handleGeoStats GET /api/geo/stats — 本地 IP 库概况 (是否已脱离三方)。
func (s *Server) handleGeoStats(w http.ResponseWriter, _ *http.Request) {
	if s.geo == nil {
		writeOK(w, map[string]any{"ready": false})
		return
	}
	st := s.geo.Stats()
	writeOK(w, map[string]any{
		"ready": true, "cidr_ranges": st.CIDRRanges, "mmdb_files": st.MMDBFiles,
		"mmdb_type": st.MMDBType, "api_mode": st.APIMode, "local_only": s.geo.LocalOnly(),
	})
}

// handleGeoLookup GET /api/geo/lookup?ip= — 手动验证某个 IP 的解析结果 (排障用)。
func (s *Server) handleGeoLookup(w http.ResponseWriter, r *http.Request) {
	ip := r.URL.Query().Get("ip")
	if ip == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if s.geo == nil {
		writeErr(w, http.StatusServiceUnavailable, ErrBadRequest)
		return
	}
	loc := s.geo.Lookup(r.Context(), ip)
	province := store.NormalizeProvince(loc.Province)
	writeOK(w, map[string]any{
		"ip": ip, "country": loc.Country, "province": province,
		"province_raw": loc.Province, "city": loc.City,
		"area": store.AreaForProvince(province), "source": loc.Source,
	})
}
