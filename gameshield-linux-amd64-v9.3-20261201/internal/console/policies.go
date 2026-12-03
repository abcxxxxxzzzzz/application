package console

import (
	"net/http"
	"strings"
	"time"

	"gameshield/internal/store"
)

// ---------------- 国家 ACL ----------------

func (s *Server) handleListCountryACL(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListCountryACL(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, list)
}

func (s *Server) handleSaveCountryACL(w http.ResponseWriter, r *http.Request) {
	var p store.CountryACL
	if err := readBody(r, &p); err != nil || p.Mode != "allow" && p.Mode != "deny" || p.Countries == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	// 规范化国家代码
	codes := strings.Split(p.Countries, ",")
	for i := range codes {
		codes[i] = strings.ToUpper(strings.TrimSpace(codes[i]))
	}
	p.Countries = strings.Join(codes, ",")
	if err := s.st.SaveCountryACL(r.Context(), &p); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, p)
}

func (s *Server) handleDeleteCountryACL(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.DeleteCountryACL(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// ---------------- IP 黑名单 ----------------

func (s *Server) handleListBlacklist(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListBlacklist(r.Context(), 500)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, list)
}

func (s *Server) handleAddBlacklist(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IPCIDR     string `json:"ip_cidr"`
		AppID      int64  `json:"app_id"`
		Reason     string `json:"reason"`
		Detail     string `json:"detail"`
		ExpireMins int    `json:"expire_mins"` // 0 = 永久
	}
	if err := readBody(r, &req); err != nil || req.IPCIDR == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if req.Reason == "" {
		req.Reason = "manual"
	}
	expire := time.Now().Add(24 * 365 * 10 * time.Hour) // 永久用远期时间替代
	if req.ExpireMins > 0 {
		expire = time.Now().Add(time.Duration(req.ExpireMins) * time.Minute)
	}
	b := &store.IPBlacklist{
		IPCIDR: req.IPCIDR, AppID: req.AppID, Reason: req.Reason, Detail: req.Detail,
	}
	if err := s.st.AddBlacklist(r.Context(), b, expire); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, b)
}

func (s *Server) handleDeleteBlacklist(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.DeleteBlacklist(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// ---------------- CC 策略 ----------------

func (s *Server) handleListCCPolicies(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListCCPolicies(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, list)
}

func (s *Server) handleSaveCCPolicy(w http.ResponseWriter, r *http.Request) {
	var p store.CCPolicy
	if err := readBody(r, &p); err != nil ||
		p.WindowSec <= 0 || p.MaxRequests <= 0 || (p.Action != "reject" && p.Action != "ban") {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.SaveCCPolicy(r.Context(), &p); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, p)
}

func (s *Server) handleDeleteCCPolicy(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.DeleteCCPolicy(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}
