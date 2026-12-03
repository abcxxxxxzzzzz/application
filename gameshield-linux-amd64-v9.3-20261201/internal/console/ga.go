package console

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"gameshield/internal/store"
)

// validPort 校验端口范围 (1-65535)。
func validPort(p int) bool { return p > 0 && p <= 65535 }

// normalizeProtocol 协议只允许 tcp / udp 两种, 其余一律拒绝。
func normalizeProtocol(p string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", "tcp":
		return "tcp", true
	case "udp":
		return "udp", true
	default:
		return "", false
	}
}

// validateGAPorts 校验并归一化 GA 端口配置, 同时回填兼容字段 tcp_port/udp_port。
// 有端口映射时以映射为准 (一个入口多个端口汇聚到同一节点); 否则要求显式 TCP/UDP 端口。
func validateGAPorts(g *store.GAEndpoint) error {
	if len(g.Ports) == 0 {
		if !validPort(g.TCPPort) && !validPort(g.UDPPort) {
			return errors.New("请至少配置一个端口（1-65535）")
		}
		return nil
	}
	seen := make(map[string]bool, len(g.Ports))
	out := make([]store.GAPortMapping, 0, len(g.Ports))
	for i, p := range g.Ports {
		if !validPort(p.ListenPort) {
			return fmt.Errorf("第 %d 个端口不合法：%d（必须是 1-65535 的数字）", i+1, p.ListenPort)
		}
		proto, ok := normalizeProtocol(p.Protocol)
		if !ok {
			return fmt.Errorf("第 %d 个端口的协议只能选 TCP 或 UDP，当前为 %q", i+1, p.Protocol)
		}
		key := proto + ":" + strconv.Itoa(p.ListenPort)
		if seen[key] {
			return fmt.Errorf("端口 %d/%s 重复，请删除多余的一行", p.ListenPort, strings.ToUpper(proto))
		}
		seen[key] = true
		p.Protocol = proto
		p.ServiceID = strings.TrimSpace(p.ServiceID)
		if len(p.ServiceID) > 64 {
			return fmt.Errorf("第 %d 个端口的业务标识过长（最多 64 字符）", i+1)
		}
		out = append(out, p)
	}
	g.Ports = out

	// 回填旧字段, 供只认 tcp_port/udp_port 的旧版 SDK 兼容
	for _, p := range g.Ports {
		if p.Protocol == "udp" {
			if g.UDPPort == 0 {
				g.UDPPort = p.ListenPort
			}
		} else if g.TCPPort == 0 {
			g.TCPPort = p.ListenPort
		}
	}
	// 只有单一协议时, 用首个端口补齐另一字段, 避免 0 值写入 NOT NULL 列
	if g.TCPPort == 0 {
		g.TCPPort = g.Ports[0].ListenPort
	}
	if g.UDPPort == 0 {
		g.UDPPort = g.Ports[0].ListenPort
	}
	return nil
}

// handleListGAEndpoints GET /api/ga/endpoints — GA 接入点列表 (含后端健康状态)。
func (s *Server) handleListGAEndpoints(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListGAEndpoints(r.Context(), s.cfg.NodeOfflineAfter)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, list)
}

// handleCreateGAEndpoint POST /api/ga/endpoints — 新增 GA 接入点。
func (s *Server) handleCreateGAEndpoint(w http.ResponseWriter, r *http.Request) {
	var g store.GAEndpoint
	if err := readBody(r, &g); err != nil || g.Name == "" || g.PublicIP == "" || g.BackendNodeID == 0 {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	// GA 监听端口: 以端口映射为准; 未提供映射时要求显式 TCP/UDP 端口
	if err := validateGAPorts(&g); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	if g.Country == "" {
		g.Country = "CN"
	}
	// 继承回源节点的大区与线路组: GA 入口必须与回源节点同属一条租户线路
	if n, nErr := s.st.NodeByID(r.Context(), g.BackendNodeID, s.cfg.NodeOfflineAfter); nErr == nil {
		if g.Area == "" {
			g.Area = store.AreaOfNode(n.Area, n.Province)
		}
		if g.NodeGroup == "" {
			g.NodeGroup = n.NodeGroup
		}
	} else if g.NodeGroup == "" {
		g.NodeGroup = g.Country + "-unknown"
	}
	if g.Weight <= 0 {
		g.Weight = 100
	}
	g.Enabled = true
	if err := s.st.CreateGAEndpoint(r.Context(), &g); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, g)
}

// handleUpdateGAEndpoint PUT /api/ga/endpoints/{id}
func (s *Server) handleUpdateGAEndpoint(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var g store.GAEndpoint
	if err := readBody(r, &g); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := validateGAPorts(&g); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	g.ID = id
	if err := s.st.UpdateGAEndpoint(r.Context(), &g); err != nil {
		if err == store.ErrNotFound {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// handleDeleteGAEndpoint DELETE /api/ga/endpoints/{id}
func (s *Server) handleDeleteGAEndpoint(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.DeleteGAEndpoint(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// handleListGAPorts GET /api/ga/endpoints/{id}/ports — GA 入口的端口映射。
func (s *Server) handleListGAPorts(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	ports, err := s.st.ListGAPortMappings(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, ports)
}

// handleSetGAPorts PUT /api/ga/endpoints/{id}/ports — 全量替换端口映射。
// 一个 GA 入口可配置多个端口, 全部回源到同一个 SDK 节点。
func (s *Server) handleSetGAPorts(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var req struct {
		Ports []store.GAPortMapping `json:"ports"`
	}
	if err := readBody(r, &req); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	tmp := &store.GAEndpoint{ID: id, Ports: req.Ports}
	if err := validateGAPorts(tmp); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	if err := s.st.ReplaceGAPortMappings(r.Context(), id, tmp.Ports); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	ports, err := s.st.ListGAPortMappings(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, ports)
}
