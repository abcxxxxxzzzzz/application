package console

import (
	"net/http"

	"gameshield/internal/store"
)

// handleListNodes GET /api/nodes — 节点状态 + 心跳新鲜度。
func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.st.ListNodes(r.Context(), false, s.cfg.NodeOfflineAfter)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nodes)
}

// handleCreateNode POST /api/nodes — 新增自管节点。
func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	var n store.Node
	if err := readBody(r, &n); err != nil || n.Name == "" || n.PublicIP == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if n.TCPPort == 0 {
		n.TCPPort = 9001
	}
	if n.UDPPort == 0 {
		n.UDPPort = 9002
	}
	if n.Country == "" {
		n.Country = "CN"
	}
	// 节点角色: primary=大区主节点 / default=默认兜底 / backup=备用
	switch n.NodeRole {
	case "primary", "default", "backup":
	default:
		n.NodeRole = "primary"
	}
	if n.IsDefault && n.NodeRole == "primary" {
		n.NodeRole = "default"
	}
	// 大区: 未填写时按省份反查; 地域/运营商不再要求人工填写
	n.Area = store.AreaOfNode(n.Area, n.Province)
	// 选「默认」= 不限大区, 任何来源大区没有专属节点时兜底, 角色自动降为 default
	if n.Area == store.AreaDefault {
		n.NodeRole = "default"
	}
	if n.Region == "" {
		n.Region = n.Area
	}
	if n.ISP == "" {
		n.ISP = "multi"
	}
	// 线路组: 未选择时按大区自动归入「默认-大区」(不存在会自动创建),
	// 这样新增节点只需指定大区即可完成归属。
	if n.NodeGroup == "" {
		switch n.Area {
		case "":
			n.NodeGroup = n.Country + "-unknown"
		case store.AreaDefault:
			n.NodeGroup = "默认-兜底"
		default:
			n.NodeGroup = "默认-" + n.Area
		}
	}
	if n.Weight <= 0 {
		n.Weight = 100
	}
	if n.Status == "" {
		n.Status = "online"
	}
	if err := s.st.CreateNode(r.Context(), &n); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, n)
}

// handleUpdateNode PUT /api/nodes/{id}
func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	var n store.Node
	if err := readBody(r, &n); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	n.ID = id
	n.Area = store.AreaOfNode(n.Area, n.Province)
	if n.Area == store.AreaDefault {
		n.NodeRole = "default" // 默认大区 = 全大区兜底
	}
	if err := s.st.UpdateNode(r.Context(), &n); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// handleDeleteNode DELETE /api/nodes/{id}
func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathInt(r, "id")
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if err := s.st.DeleteNode(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}
