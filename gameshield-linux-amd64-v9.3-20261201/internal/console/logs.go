package console

import (
	"net/http"
	"strconv"
	"time"

	"gameshield/internal/store"
)

// handleQueryLogs GET /api/logs/requests — 全链路日志查询 (支持多维度过滤)。
func (s *Server) handleQueryLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	f := store.LogFilter{
		TraceID: q.Get("trace_id"), AppID: q.Get("app_id"),
		ServiceID: q.Get("service_id"), IP: q.Get("ip"),
		Country: q.Get("country"), NodeID: q.Get("node_id"),
		Status: q.Get("status"), Start: q.Get("start"), End: q.Get("end"),
		Limit: limit,
	}
	logs, err := s.st.QueryRequestLogs(r.Context(), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, logs)
}

// handleQueryAPICalls GET /api/logs/api — 接口调用日志查询。
func (s *Server) handleQueryAPICalls(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	logs, err := s.st.QueryAPICalls(r.Context(), store.APICallFilter{
		Path: q.Get("path"), Method: q.Get("method"), Status: q.Get("status"),
		ClientIP: q.Get("client_ip"), Source: q.Get("source"),
		Start: q.Get("start"), End: q.Get("end"), Limit: limit,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, logs)
}

// handleAPICallStats GET /api/logs/api/stats — 接口调用统计。
func (s *Server) handleAPICallStats(w http.ResponseWriter, r *http.Request) {
	minutes := 10
	if v := r.URL.Query().Get("minutes"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			minutes = n
		}
	}
	rows, err := s.st.DB().QueryContext(r.Context(), `SELECT
		COUNT(*), SUM(status>=400), AVG(duration_ms),
		SUM(source='admin'), SUM(source='schedule'), SUM(source='node')
		FROM api_call_logs WHERE called_at > NOW() - INTERVAL ? MINUTE`, minutes)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	var total, errors, admin, schedule, node int64
	var avgMS float64
	if rows.Next() {
		_ = rows.Scan(&total, &errors, &avgMS, &admin, &schedule, &node)
	}
	writeOK(w, map[string]any{
		"total": total, "errors": errors, "avg_ms": avgMS,
		"admin": admin, "schedule": schedule, "node": node,
		"minutes": minutes, "generated_at": time.Now().Format(time.RFC3339),
	})
}

// handleLogStats GET /api/logs/stats — 链路日志概览 (用于大盘)。
func (s *Server) handleLogStats(w http.ResponseWriter, r *http.Request) {
	minutes := 10
	if v := r.URL.Query().Get("minutes"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			minutes = n
		}
	}
	rows, err := s.st.DB().QueryContext(r.Context(), `SELECT
		COUNT(*),
		SUM(status='rejected'),
		SUM(status='upstream_failed'),
		SUM(auth_result='bad_signature'),
		SUM(country_result='denied'),
		SUM(cc_result='denied'),
		AVG(duration_ms)
		FROM request_logs WHERE connected_at > NOW() - INTERVAL ? MINUTE`, minutes)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	var total, rejected, upstreamFail, badSig, countryDeny, ccDeny int64
	var avgMS float64
	if rows.Next() {
		_ = rows.Scan(&total, &rejected, &upstreamFail, &badSig, &countryDeny, &ccDeny, &avgMS)
	}
	writeOK(w, map[string]any{
		"total": total, "rejected": rejected, "upstream_failed": upstreamFail,
		"bad_signature": badSig, "country_denied": countryDeny, "cc_denied": ccDeny,
		"avg_ms": avgMS, "minutes": minutes,
		"generated_at": time.Now().Format(time.RFC3339),
	})
}
