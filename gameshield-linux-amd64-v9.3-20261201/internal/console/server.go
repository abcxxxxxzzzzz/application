package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gameshield/internal/config"
	"gameshield/internal/geoip"
	"gameshield/internal/notify"
	"gameshield/internal/store"
)

// 统一业务错误。
var (
	ErrUnauthorized  = errors.New("console: unauthorized")
	ErrForbidden     = errors.New("console: forbidden")
	ErrBadRequest    = errors.New("console: bad request")
	ErrWrongPassword = errors.New("原密码不正确")
	ErrSamePassword  = errors.New("新密码不能与原密码相同")
)

// Server 控制中心 HTTP 服务。
type Server struct {
	cfg       *config.ConsoleConfig
	st        *store.Store
	auth      *AuthService
	scheduler *Scheduler
	apiLogs   *APICallSink
	geo       *geoip.Resolver
	tg        *notify.Telegram
	alertMu   sync.Mutex
	alertLast map[string]time.Time
	logger    *slog.Logger
	reqID     atomic.Int64
}

// NewServer 组装控制中心。
func NewServer(cfg *config.ConsoleConfig, st *store.Store, logger *slog.Logger) (*Server, error) {
	if cfg.NodeToken == "" {
		return nil, errors.New("console: node_token is required")
	}
	sched, err := NewScheduler(st, logger, cfg.SchedulerPrivateKey, cfg.OSSPushURL, cfg.NodeOfflineAfter)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, st: st, logger: logger, scheduler: sched,
		tg: notify.NewTelegram(), alertLast: make(map[string]time.Time),
	}
	sched.alertFn = s.alert
	geo, geoErr := geoip.NewWithOptions(geoip.Options{
		CIDRFile:   cfg.GeoIPCIDRFile,
		MMDBFile:   cfg.GeoIPMMDBFile,
		APIURL:     cfg.GeoIPURL,
		CacheTTL:   cfg.GeoIPCacheTTL,
		APIQPM:     cfg.GeoIPAPIQPM,
		APITimeout: cfg.GeoIPAPITimeout,
	})
	if geoErr != nil {
		// 本地库损坏时不能让 s.geo 为 nil, 否则调度链路会空指针; 退化为"全未知"
		logger.Warn("geoip 初始化失败, 大区调度退化为默认节点", "err", geoErr)
		geo, _ = geoip.NewWithOptions(geoip.Options{DisableAPI: true})
	}
	if geo != nil {
		s.geo = geo
		st := geo.Stats()
		logger.Info("geoip 已加载",
			"cidr_ranges", st.CIDRRanges, "mmdb_files", st.MMDBFiles,
			"mmdb_type", st.MMDBType, "api", st.APIMode)
		if !geo.LocalOnly() && st.MMDBFiles == 0 && st.CIDRRanges < 1000 {
			logger.Warn("本地 IP 库几乎为空, 绝大多数 IP 将查询三方接口; " +
				"生产环境请配置 geoip_mmdb_file (GeoLite2-City.mmdb 等) 并把 geoip_url 留空")
		}
	}
	s.apiLogs = NewAPICallSink(st, logger)
	s.auth = NewAuthService(st, cfg.AdminTokenTTL)
	return s, nil
}

// StartBackground 启动后台任务 (接口调用日志批量落库)。
func (s *Server) StartBackground(ctx context.Context) {
	go s.apiLogs.Run(ctx, 2*time.Second)
}

// Handler 返回完整路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// ---- 公开接口 ----
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("GET /api/schedule", s.handleSchedule)              // SDK 调度 API
	mux.HandleFunc("GET /api/schedule/pubkey", s.handleSchedulePubkey) // 调度验签公钥
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /ready", s.handleHealth)

	// ---- 管理端 (Bearer Token) ----
	s.admin(mux, "GET /api/auth/me", s.handleMe)
	s.admin(mux, "POST /api/auth/password", s.handleChangePassword)
	s.admin(mux, "GET /api/apps", s.handleListApps)
	s.admin(mux, "POST /api/apps", s.handleCreateApp)
	s.admin(mux, "POST /api/apps/{id}/rotate", s.handleRotateSecret)
	s.admin(mux, "POST /api/apps/{id}/status", s.handleAppStatus)
	s.admin(mux, "DELETE /api/apps/{id}", s.handleDeleteApp)
	s.admin(mux, "GET /api/rules", s.handleListRules)
	s.admin(mux, "POST /api/rules", s.handleCreateRule)
	s.admin(mux, "PUT /api/rules/{id}", s.handleUpdateRule)
	s.admin(mux, "DELETE /api/rules/{id}", s.handleDeleteRule)
	s.admin(mux, "GET /api/nodes", s.handleListNodes)
	s.admin(mux, "POST /api/nodes", s.handleCreateNode)
	s.admin(mux, "PUT /api/nodes/{id}", s.handleUpdateNode)
	s.admin(mux, "DELETE /api/nodes/{id}", s.handleDeleteNode)
	s.admin(mux, "POST /api/nodes/{id}/group", s.handleAttachNode)

	s.admin(mux, "GET /api/ga/endpoints", s.handleListGAEndpoints)
	s.admin(mux, "POST /api/ga/endpoints", s.handleCreateGAEndpoint)
	s.admin(mux, "PUT /api/ga/endpoints/{id}", s.handleUpdateGAEndpoint)
	s.admin(mux, "DELETE /api/ga/endpoints/{id}", s.handleDeleteGAEndpoint)
	s.admin(mux, "GET /api/ga/endpoints/{id}/ports", s.handleListGAPorts)
	s.admin(mux, "PUT /api/ga/endpoints/{id}/ports", s.handleSetGAPorts)

	s.admin(mux, "GET /api/policies/country", s.handleListCountryACL)
	s.admin(mux, "POST /api/policies/country", s.handleSaveCountryACL)
	s.admin(mux, "DELETE /api/policies/country/{id}", s.handleDeleteCountryACL)
	s.admin(mux, "GET /api/policies/blacklist", s.handleListBlacklist)
	s.admin(mux, "POST /api/policies/blacklist", s.handleAddBlacklist)
	s.admin(mux, "DELETE /api/policies/blacklist/{id}", s.handleDeleteBlacklist)
	s.admin(mux, "GET /api/policies/cc", s.handleListCCPolicies)
	s.admin(mux, "POST /api/policies/cc", s.handleSaveCCPolicy)
	s.admin(mux, "DELETE /api/policies/cc/{id}", s.handleDeleteCCPolicy)

	s.admin(mux, "GET /api/logs/requests", s.handleQueryLogs)
	s.admin(mux, "GET /api/logs/stats", s.handleLogStats)
	s.admin(mux, "GET /api/logs/api", s.handleQueryAPICalls)
	s.admin(mux, "GET /api/logs/api/stats", s.handleAPICallStats)

	s.admin(mux, "GET /api/monitor/stats", s.handleMonitorStats)
	s.admin(mux, "GET /api/monitor/bans", s.handleMonitorBans)
	s.admin(mux, "GET /api/monitor/events", s.handleMonitorEvents)
	s.admin(mux, "GET /api/monitor/events/stats", s.handleEventStats)
	s.admin(mux, "GET /api/monitor/app", s.handleAppMetrics)
	s.admin(mux, "GET /api/monitor/apps", s.handleAppMetricsOverview)
	s.admin(mux, "GET /api/groups", s.handleListGroups)
	s.admin(mux, "POST /api/groups/bind", s.handleAutoBind)
	s.admin(mux, "POST /api/groups/bind-all", s.handleAutoBindAll)
	s.admin(mux, "GET /api/line-groups", s.handleListLineGroups)
	s.admin(mux, "POST /api/line-groups", s.handleCreateGroup)
	s.admin(mux, "PUT /api/line-groups/{id}", s.handleUpdateGroup)
	s.admin(mux, "DELETE /api/line-groups/{id}", s.handleDeleteGroup)
	s.admin(mux, "POST /api/line-groups/{id}/route", s.handleSetGroupRoute)
	s.admin(mux, "GET /api/apps/{id}/group", s.handleAppGroup)
	s.admin(mux, "POST /api/apps/{id}/group", s.handleBindGroup)
	s.admin(mux, "POST /api/apps/{id}/unbind-group", s.handleUnbindGroup)
	s.admin(mux, "GET /api/geo/province", s.handleProvinceForCity)
	s.admin(mux, "GET /api/geo/stats", s.handleGeoStats)
	s.admin(mux, "GET /api/geo/lookup", s.handleGeoLookup)
	s.admin(mux, "GET /api/areas", s.handleAreas)
	s.admin(mux, "GET /api/schedule/preview", s.handleSchedulePreview)

	// 全局异常通知 (Telegram)
	s.admin(mux, "GET /api/alerts/settings", s.handleAlertSettings)
	s.admin(mux, "PUT /api/alerts/settings", s.handleSaveAlertSettings)
	s.admin(mux, "GET /api/alerts/logs", s.handleAlertLogs)
	s.admin(mux, "POST /api/alerts/test", s.handleAlertTest)
	s.admin(mux, "GET /api/alerts/types", s.handleAlertTypes)

	// ---- 内部节点接口 (X-Node-Token) ----
	mux.HandleFunc("POST /internal/terminal", s.handleTerminalHeartbeat) // SDK 终端心跳 (app_key 校验)
	mux.HandleFunc("GET /internal/routes", s.nodeAuth(s.handleInternalRoutes))
	mux.HandleFunc("POST /internal/report", s.nodeAuth(s.handleInternalReport))
	mux.HandleFunc("POST /internal/node/heartbeat", s.nodeAuth(s.handleHeartbeat))
	mux.HandleFunc("POST /internal/violations", s.nodeAuth(s.handleViolation))
	mux.HandleFunc("POST /internal/logs", s.nodeAuth(s.handleLogsUpload))

	// ---- 控制台前端 (embed) ----
	mux.Handle("/", s.static())

	return s.withMiddleware(mux)
}

// admin 注册需要 Bearer 认证的管理端路由。
func (s *Server) admin(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	mux.HandleFunc(pattern, s.bearerAuth(h))
}

// withMiddleware 全局中间件: RequestID -> 接口调用日志 -> CORS -> 错误兜底。
func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := s.reqID.Add(1)
		traceID := toString(id)
		r.Header.Set("X-Request-Id", traceID)
		start := timeNow()

		// CORS (显式来源, 不用 *)
		origin := r.Header.Get("Origin")
		for _, o := range s.cfg.CORSOrigins {
			if o == origin {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				break
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// 请求体预览 (脱敏), 静态资源不记录 body
		isStatic := !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/internal/")
		var reqPreview []byte
		if !isStatic {
			reqPreview = readBodyPreview(r, 1024)
		}
		rec := &captureWriter{ResponseWriter: w, status: 200, limit: 2048}

		var errText string
		defer func() {
			if p := recover(); p != nil {
				errText = fmt.Sprint(p)
				s.logger.Error("panic", "request_id", traceID, "path", r.URL.Path, "panic", p)
				writeJSON(rec, http.StatusInternalServerError,
					map[string]any{"code": "INTERNAL_ERROR", "message": "internal error"})
			}

			s.logger.Info("http",
				"request_id", traceID, "method", r.Method, "path", r.URL.Path,
				"status", rec.status, "duration_ms", timeSinceMS(start),
				"client_ip", clientIPFromRequest(r))

			// 静态资源与 OPTIONS 不入接口调用日志
			if isStatic {
				return
			}
			s.apiLogs.Push(store.APICallLog{
				TraceID: traceID, Method: r.Method, Path: r.URL.Path,
				Query: sanitizeQuery(r.URL.RawQuery), Status: rec.status,
				DurationMS: timeSinceMS(start), ClientIP: clientIPFromRequest(r),
				Source:   classifySource(r.URL.Path),
				ReqBody:  sanitizeBody(reqPreview, 1024),
				RespBody: sanitizeBody(rec.buf.Bytes(), 2048),
				Error:    errText,
				CalledAt: start.Format("2006-01-02 15:04:05.000"),
			})
		}()
		next.ServeHTTP(rec, r)
	})
}

// bearerAuth 管理端 Bearer 认证。
func (s *Server) bearerAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" || !s.auth.Validate(token) {
			writeErr(w, http.StatusUnauthorized, ErrUnauthorized)
			return
		}
		next(w, r)
	}
}

// nodeAuth 节点令牌认证。
func (s *Server) nodeAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Node-Token") != s.cfg.NodeToken {
			writeErr(w, http.StatusUnauthorized, ErrUnauthorized)
			return
		}
		next(w, r)
	}
}

// ---------------------------------------------------------------------
// 通用工具
// ---------------------------------------------------------------------

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"code": http.StatusText(status), "message": err.Error()})
}

func writeOK(w http.ResponseWriter, v any) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": v})
}

func readBody(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.Join(ErrBadRequest, err)
	}
	return nil
}
