package console

import (
	"errors"
	"net/http"
	"strconv"

	"gameshield/internal/store"
)

// validateRule 校验转发规则入参。
func validateRule(r *store.ForwardRule) error {
	if r.AppID <= 0 || r.ServiceID == "" {
		return errors.New("app_id and service_id are required")
	}
	if r.Protocol != "tcp" && r.Protocol != "udp" {
		return errors.New("protocol must be tcp or udp")
	}
	if r.ListenPort <= 0 || r.ListenPort > 65535 ||
		r.OriginPort <= 0 || r.OriginPort > 65535 || r.OriginIP == "" {
		return errors.New("invalid port or origin ip")
	}
	switch r.PassthroughMode {
	case "toa", "proxy_protocol_v1", "proxy_protocol_v2":
	default:
		return errors.New("passthrough_mode must be toa | proxy_protocol_v1 | proxy_protocol_v2")
	}
	return nil
}

// handleListRules GET /api/rules?app_id=
func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request) {
	appID, _ := strconv.ParseInt(r.URL.Query().Get("app_id"), 10, 64)
	rules, err := s.st.ListRules(r.Context(), appID, false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, rules)
}

// handleCreateRule POST /api/rules
func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	var rule store.ForwardRule
	if err := readBody(r, &rule); err != nil || validateRule(&rule) != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	rule.Enabled = true
	if err := s.st.CreateRule(r.Context(), &rule); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, rule)
}

// handleUpdateRule PUT /api/rules/{id}
func (s *Server) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var rule store.ForwardRule
	if err := readBody(r, &rule); err != nil || validateRule(&rule) != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	rule.ID = id
	if err := s.st.UpdateRule(r.Context(), &rule); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, rule)
}

// handleDeleteRule DELETE /api/rules/{id}?app_id=
func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	appID, _ := strconv.ParseInt(r.URL.Query().Get("app_id"), 10, 64)
	if err := s.st.DeleteRule(r.Context(), id, appID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}
