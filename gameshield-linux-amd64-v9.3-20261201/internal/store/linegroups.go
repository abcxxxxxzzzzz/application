package store

import (
	"context"
	"database/sql"
	"errors"
)

var (
	// ErrGroupTaken 线路组已被其他 APP 独占。
	ErrGroupTaken = errors.New("store: line group already bound to another app")
	// ErrGATaken GA 入口已被其他线路组占用。
	ErrGATaken = errors.New("store: ga endpoint already bound to another line group")
	// ErrGAGroupMismatch GA 入口的回源节点不属于该线路组。
	ErrGAGroupMismatch = errors.New("store: ga endpoint backend node not in this line group")
	// ErrBackupTaken 备用节点已被其他线路组占用。
	ErrBackupTaken = errors.New("store: backup node already bound to another line group")
)

// LineGroup 线路组 = 一个 APP 独占的完整线路:
//   - 组内节点 (nodes.node_group = 组名), 按大区分布
//   - 主用 GA 入口 (ga_endpoint_id): 阿里云 GA 多端口汇聚到组内某个 SDK 节点
//   - 备用节点 (backup_node_id): 自购云服务器, 仅主线路异常时切换
//
// 一个组只能被一个 APP 独占, 租户之间不共用线路。
type LineGroup struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	AppID        int64  `json:"app_id"` // 0=未分配
	Province     string `json:"province"`
	Area         string `json:"area"`           // 覆盖大区 (空=多区域混合)
	GAEndpointID int64  `json:"ga_endpoint_id"` // 主用 GA 入口, 0=无
	BackupNodeID int64  `json:"backup_node_id"` // 备用节点, 0=无
	GAName       string `json:"ga_name"`        // 主用 GA 名称 (展示用)
	BackupName   string `json:"backup_name"`    // 备用节点名称 (展示用)
	Description  string `json:"description"`
	NodeCount    int    `json:"node_count"`  // 组内节点总数
	AliveCount   int    `json:"alive_count"` // 组内健康节点数
}

const lineGroupSelect = `SELECT g.id, g.name, IFNULL(g.app_id,0), g.province, g.area,
	IFNULL(g.ga_endpoint_id,0), IFNULL(g.backup_node_id,0), g.description,
	COUNT(n.id),
	IFNULL(SUM(IF(n.status='online' AND n.last_seen > NOW() - INTERVAL ? SECOND,1,0)),0)
	FROM line_groups g LEFT JOIN nodes n ON n.node_group = g.name`

func scanLineGroup(rows *sql.Rows) (LineGroup, error) {
	var g LineGroup
	err := rows.Scan(&g.ID, &g.Name, &g.AppID, &g.Province, &g.Area,
		&g.GAEndpointID, &g.BackupNodeID, &g.Description, &g.NodeCount, &g.AliveCount)
	return g, err
}

// ListLineGroups 列出全部线路组及节点数。
func (s *Store) ListLineGroups(ctx context.Context, offlineAfterSec int) ([]LineGroup, error) {
	rows, err := s.db.QueryContext(ctx, lineGroupSelect+` GROUP BY g.id ORDER BY g.id`, offlineAfterSec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LineGroup
	for rows.Next() {
		g, err := scanLineGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.attachLineGroupNames(ctx, out)
	return out, nil
}

// attachLineGroupNames 填充主用 GA 与备用节点名称 (展示用, 失败不影响主流程)。
func (s *Store) attachLineGroupNames(ctx context.Context, list []LineGroup) {
	for i := range list {
		g := &list[i]
		if g.GAEndpointID > 0 {
			_ = s.db.QueryRowContext(ctx, `SELECT name FROM ga_endpoints WHERE id=?`, g.GAEndpointID).Scan(&g.GAName)
		}
		if g.BackupNodeID > 0 {
			_ = s.db.QueryRowContext(ctx, `SELECT name FROM nodes WHERE id=?`, g.BackupNodeID).Scan(&g.BackupName)
		}
	}
}

// BindLineGroup 独占绑定线路组到 APP: 已被其他 APP 占用则拒绝。
func (s *Store) BindLineGroup(ctx context.Context, appID int64, groupID int64) (*LineGroup, error) {
	var g LineGroup
	err := s.db.QueryRowContext(ctx, `SELECT id,name,IFNULL(app_id,0),province,area,
		IFNULL(ga_endpoint_id,0),IFNULL(backup_node_id,0),description
		FROM line_groups WHERE id=?`, groupID).
		Scan(&g.ID, &g.Name, &g.AppID, &g.Province, &g.Area,
			&g.GAEndpointID, &g.BackupNodeID, &g.Description)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if g.AppID != 0 && g.AppID != appID {
		return nil, ErrGroupTaken
	}
	// 该 APP 若已绑定其他组, 先释放旧组
	_, _ = s.db.ExecContext(ctx, `UPDATE line_groups SET app_id=NULL WHERE app_id=?`, appID)
	if _, err := s.db.ExecContext(ctx, `UPDATE line_groups SET app_id=? WHERE id=?`, appID, groupID); err != nil {
		return nil, err
	}
	g.AppID = appID
	_, _ = s.db.ExecContext(ctx, `UPDATE apps SET node_group=? WHERE id=?`, g.Name, appID)
	_, _ = s.db.ExecContext(ctx, `INSERT INTO app_group_bindings (app_id,node_group,reason,auto,line_group_id)
		VALUES (?,?,?,0,?) ON DUPLICATE KEY UPDATE node_group=VALUES(node_group),
			reason=VALUES(reason), auto=0, line_group_id=VALUES(line_group_id)`,
		appID, g.Name, "manual exclusive bind", groupID)
	return &g, nil
}

// UnbindLineGroup 释放 APP 的线路组 (同时清除 APP 侧绑定, 避免调度仍命中已释放的组)。
func (s *Store) UnbindLineGroup(ctx context.Context, appID int64) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE line_groups SET app_id=NULL WHERE app_id=?`, appID); err != nil {
		return err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE apps SET node_group='auto' WHERE id=?`, appID)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM app_group_bindings WHERE app_id=?`, appID)
	return nil
}

// GroupByApp 查询 APP 独占绑定的线路组。
func (s *Store) GroupByApp(ctx context.Context, appID int64) (*LineGroup, error) {
	rows, err := s.db.QueryContext(ctx, lineGroupSelect+` WHERE g.app_id=? GROUP BY g.id`, 30, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, nil
	}
	g, err := scanLineGroup(rows)
	if err != nil {
		return nil, err
	}
	list := []LineGroup{g}
	s.attachLineGroupNames(ctx, list)
	return &list[0], nil
}

// LineGroupByID 按 ID 查询线路组。
func (s *Store) LineGroupByID(ctx context.Context, groupID int64) (*LineGroup, error) {
	rows, err := s.db.QueryContext(ctx, lineGroupSelect+` WHERE g.id=? GROUP BY g.id`, 30, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, ErrNotFound
	}
	g, err := scanLineGroup(rows)
	if err != nil {
		return nil, err
	}
	list := []LineGroup{g}
	s.attachLineGroupNames(ctx, list)
	return &list[0], nil
}

// CreateLineGroup 新建线路组。
func (s *Store) CreateLineGroup(ctx context.Context, g *LineGroup) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO line_groups (name,province,area,description)
		VALUES (?,?,?,?)`, g.Name, g.Province, g.Area, g.Description)
	if err != nil {
		return err
	}
	g.ID, _ = res.LastInsertId()
	return nil
}

// UpdateLineGroup 修改线路组的覆盖大区与说明。
// 名称不参与修改: 它是 nodes.node_group 的归属键, 改名会让组内节点失去归属。
func (s *Store) UpdateLineGroup(ctx context.Context, g *LineGroup) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE line_groups SET area=?, description=? WHERE id=?`,
		g.Area, g.Description, g.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// 内容未变化时 RowsAffected 为 0, 需确认记录是否存在
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM line_groups WHERE id=?`, g.ID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
	}
	return nil
}

// DeleteLineGroup 删除线路组。被 APP 占用时拒绝, 组内节点保留 (node_group 变为悬空值)。
func (s *Store) DeleteLineGroup(ctx context.Context, id int64) error {
	var appID sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT app_id FROM line_groups WHERE id=?`, id).Scan(&appID)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if appID.Valid && appID.Int64 != 0 {
		return ErrGroupTaken
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM line_groups WHERE id=?`, id)
	return err
}

// SetLineGroupRoute 设置线路组的主用 GA 入口与备用节点 (0 表示清除)。
// 独占校验: GA 入口与备用节点都不能被多个线路组同时引用, 避免租户间串线。
func (s *Store) SetLineGroupRoute(ctx context.Context, groupID int64, gaEndpointID, backupNodeID int64) error {
	if gaEndpointID > 0 {
		var taken int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM line_groups WHERE ga_endpoint_id=? AND id<>?`,
			gaEndpointID, groupID).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return ErrGATaken
		}
		// GA 回源节点必须属于该线路组, 防止把其他租户的节点接入本租户线路
		var inGroup int
		if err := s.db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM ga_endpoints g
			JOIN nodes n ON n.id = g.backend_node_id
			JOIN line_groups lg ON lg.id = ?
			WHERE g.id = ? AND n.node_group = lg.name`, groupID, gaEndpointID).Scan(&inGroup); err != nil {
			return err
		}
		if inGroup == 0 {
			return ErrGAGroupMismatch
		}
	}
	if backupNodeID > 0 {
		var taken int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM line_groups WHERE backup_node_id=? AND id<>?`,
			backupNodeID, groupID).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return ErrBackupTaken
		}
	}
	var ga, backup any
	if gaEndpointID > 0 {
		ga = gaEndpointID
	}
	if backupNodeID > 0 {
		backup = backupNodeID
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE line_groups SET ga_endpoint_id=?, backup_node_id=? WHERE id=?`,
		ga, backup, groupID)
	if err != nil {
		return err
	}
	// 线路配置原样保存时 RowsAffected 为 0, 需确认记录是否存在
	if n, _ := res.RowsAffected(); n == 0 {
		return s.requireExists(ctx, "line_groups", groupID)
	}
	return nil
}

// AttachNodeToGroup 把节点归入线路组 (设置 nodes.node_group)。
func (s *Store) AttachNodeToGroup(ctx context.Context, nodeID int64, group string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET node_group=? WHERE id=?`, group, nodeID)
	if err != nil {
		return err
	}
	// 节点本来就在该组时无需更新, 不能报不存在
	if n, _ := res.RowsAffected(); n == 0 {
		return s.requireExists(ctx, "nodes", nodeID)
	}
	return nil
}

// ProvinceForCity 城市 -> 省份 (内置映射表 + 别名)。
func (s *Store) ProvinceForCity(ctx context.Context, city string) string {
	if city == "" {
		return ""
	}
	var province string
	err := s.db.QueryRowContext(ctx, `
		SELECT province FROM geo_city_province
		WHERE city=? OR alias LIKE ? OR ? LIKE CONCAT('%',city,'%') LIMIT 1`,
		city, "%"+city+"%", city).Scan(&province)
	if err != nil {
		return ""
	}
	return province
}
