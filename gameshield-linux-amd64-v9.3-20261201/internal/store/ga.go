package store

import (
	"context"
	"strconv"
	"time"
)

// GA 端口映射: 一个阿里云 GA 入口可监听多个端口, 全部回源到同一个 SDK 节点。
// 这样多个业务 (ServiceID) 可以共用一条 GA 加速线路, 而租户之间仍然独占各自的线路组。

// attachPorts 批量填充端口映射 (一次查询, 避免 N+1)。
func (s *Store) attachPorts(ctx context.Context, list []GAEndpoint) error {
	if len(list) == 0 {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,endpoint_id,service_id,protocol,listen_port,enabled
		FROM ga_port_mappings ORDER BY endpoint_id, protocol, listen_port`)
	if err != nil {
		return err
	}
	defer rows.Close()
	byEndpoint := make(map[int64][]GAPortMapping)
	for rows.Next() {
		var p GAPortMapping
		if err := rows.Scan(&p.ID, &p.EndpointID, &p.ServiceID, &p.Protocol,
			&p.ListenPort, &p.Enabled); err != nil {
			return err
		}
		byEndpoint[p.EndpointID] = append(byEndpoint[p.EndpointID], p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range list {
		list[i].Ports = byEndpoint[list[i].ID]
	}
	return nil
}

// ListGAPortMappings 查询单个 GA 入口的端口映射。
func (s *Store) ListGAPortMappings(ctx context.Context, endpointID int64) ([]GAPortMapping, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,endpoint_id,service_id,protocol,listen_port,enabled
		FROM ga_port_mappings WHERE endpoint_id=? ORDER BY protocol, listen_port`, endpointID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GAPortMapping
	for rows.Next() {
		var p GAPortMapping
		if err := rows.Scan(&p.ID, &p.EndpointID, &p.ServiceID, &p.Protocol,
			&p.ListenPort, &p.Enabled); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ReplaceGAPortMappings 全量替换某个 GA 入口的端口映射 (事务内先删后插)。
func (s *Store) ReplaceGAPortMappings(ctx context.Context, endpointID int64, ports []GAPortMapping) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ga_port_mappings WHERE endpoint_id=?`, endpointID); err != nil {
		return err
	}
	seen := make(map[string]bool, len(ports))
	for _, p := range ports {
		proto := p.Protocol
		if proto != "udp" {
			proto = "tcp"
		}
		key := proto + ":" + strconv.Itoa(p.ListenPort)
		if seen[key] {
			continue // 同一协议端口重复, 跳过
		}
		seen[key] = true
		enabled := 1
		if !p.Enabled && p.ID != 0 {
			enabled = 0
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ga_port_mappings
			(endpoint_id,service_id,protocol,listen_port,enabled) VALUES (?,?,?,?,?)`,
			endpointID, p.ServiceID, proto, p.ListenPort, enabled); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GAEndpointsByArea 取指定大区的健康 GA 入口; area 为空时返回全部健康入口。
// 未标注大区的 GA 入口视为通用入口, 始终参与候选。
func (s *Store) GAEndpointsByArea(ctx context.Context, area string, offlineAfter time.Duration) ([]GAEndpoint, error) {
	list, err := s.ListHealthyGAEndpoints(ctx, offlineAfter)
	if err != nil {
		return nil, err
	}
	if area == "" {
		return list, nil
	}
	out := make([]GAEndpoint, 0, len(list))
	for _, g := range list {
		if g.Area == "" || g.Area == area {
			out = append(out, g)
		}
	}
	return out, nil
}
