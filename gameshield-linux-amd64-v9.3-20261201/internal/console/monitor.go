package console

import (
	"net/http"
	"strconv"
	"time"
)

// handleMonitorStats GET /api/monitor/stats?minutes=10 — 按APP聚合实时流量。
func (s *Server) handleMonitorStats(w http.ResponseWriter, r *http.Request) {
	minutes := 10
	if v := r.URL.Query().Get("minutes"); v != "" {
		if n, err := time.ParseDuration(v + "m"); err == nil {
			minutes = int(n.Minutes())
		}
	}
	stats, err := s.st.RecentStats(r.Context(), time.Duration(minutes)*time.Minute)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, stats)
}

// handleMonitorBans GET /api/monitor/bans — 封禁IP列表。
func (s *Server) handleMonitorBans(w http.ResponseWriter, r *http.Request) {
	bans, err := s.st.ListBlacklist(r.Context(), 200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, bans)
}

// handleMonitorEvents GET /api/monitor/events?limit=100 — 安全事件流。
// limit 默认 200, 上限 1000; 支持 type/app_id/since_id 过滤, 便于前端增量刷新。
func (s *Server) handleMonitorEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 200
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 1000 {
		limit = 1000
	}
	events, err := s.st.RecentEvents(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// 过滤在内存里做: 单次最多 1000 条, 成本远低于再开一条 SQL 分支
	if t := q.Get("type"); t != "" {
		kept := events[:0]
		for _, e := range events {
			if e.EventType == t {
				kept = append(kept, e)
			}
		}
		events = kept
	}
	if v := q.Get("app_id"); v != "" {
		if id, err := strconv.Atoi(v); err == nil && id > 0 {
			kept := events[:0]
			for _, e := range events {
				if e.AppID == int64(id) {
					kept = append(kept, e)
				}
			}
			events = kept
		}
	}
	writeOK(w, events)
}

// handleEventStats GET /api/monitor/events/stats?minutes=60 — 安全事件聚合。
func (s *Server) handleEventStats(w http.ResponseWriter, r *http.Request) {
	minutes := 60
	if v := r.URL.Query().Get("minutes"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			minutes = n
		}
	}
	stats, err := s.st.EventStats(r.Context(), minutes)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, stats)
}

// handleHealth GET /health /ready
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DB().PingContext(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable,
			map[string]string{"status": "degraded", "database": "down"})
		return
	}
	writeOK(w, map[string]string{"status": "ok"})
}
