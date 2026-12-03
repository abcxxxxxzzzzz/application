package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

func durationFromSec(sec int) time.Duration { return time.Duration(sec) * time.Second }

// GroupInfo 自动分组视图 (按国家/地域/ISP 聚合健康节点)。
type GroupInfo struct {
	Group      string `json:"group"`
	NodeCount  int    `json:"node_count"`
	AliveCount int    `json:"alive_count"`
	AvgLoad    int    `json:"avg_load"`
	Countries  string `json:"countries"`
	Regions    string `json:"regions"`
	ISPs       string `json:"isps"`
	Suggestion string `json:"suggestion"` // best / healthy / empty
}

// AppGroupBinding APP 与节点组的绑定关系。
type AppGroupBinding struct {
	AppID     int64  `json:"app_id"`
	NodeGroup string `json:"node_group"`
	Reason    string `json:"reason"`
	Auto      bool   `json:"auto"`
	BoundAt   string `json:"bound_at"`
}

// ListGroups 自动聚合节点组: 不依赖人工填写的 node_group, 而是按
// country + region 归并, 统计健康节点数与平均负载, 供控制台选择。
func (s *Store) ListGroups(ctx context.Context, offlineAfterSec int) ([]GroupInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			CONCAT(IFNULL(NULLIF(country,''),'ZZ'), '-', IFNULL(NULLIF(region,''),'unknown')) AS grp,
			COUNT(*) AS total,
			SUM(IF(status='online' AND last_seen > NOW() - INTERVAL ? SECOND, 1, 0)) AS alive,
			AVG(load_pct) AS avgload,
			GROUP_CONCAT(DISTINCT country) AS countries,
			GROUP_CONCAT(DISTINCT region) AS regions,
			GROUP_CONCAT(DISTINCT isp) AS isps
		FROM nodes GROUP BY grp ORDER BY alive DESC, avgload ASC`, offlineAfterSec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GroupInfo
	for rows.Next() {
		var g GroupInfo
		var countries, regions, isps sql.NullString
		if err := rows.Scan(&g.Group, &g.NodeCount, &g.AliveCount, &g.AvgLoad,
			&countries, &regions, &isps); err != nil {
			return nil, err
		}
		g.Countries, g.Regions, g.ISPs = countries.String, regions.String, isps.String
		g.Suggestion = "empty"
		if g.AliveCount > 0 {
			g.Suggestion = "healthy"
		}
		out = append(out, g)
	}
	if len(out) > 0 {
		out[0].Suggestion = "best"
	}
	return out, rows.Err()
}

// AutoBindGroup 为单个 APP 自动选择最优分组: 健康节点最多, 负载最低。
// 返回绑定结果并 upsert 到 app_group_bindings, 同时更新 apps.node_group。
// AutoBindGroup 从"空闲"线路组中选健康节点最多的组独占绑定。
// 已被其他 APP 占用的组不会被抢占; 没有空闲组时返回 ErrGroupTaken。
func (s *Store) AutoBindGroup(ctx context.Context, appID int64, offlineAfterSec int) (*AppGroupBinding, error) {
	groups, err := s.ListLineGroups(ctx, offlineAfterSec)
	if err != nil {
		return nil, err
	}
	var best *LineGroup
	for i := range groups {
		g := &groups[i]
		if g.AppID != 0 && g.AppID != appID {
			continue // 已被其他 APP 独占
		}
		if g.AliveCount == 0 {
			continue
		}
		if best == nil || g.AliveCount > best.AliveCount {
			best = g
		}
	}
	if best == nil {
		return nil, ErrGroupTaken
	}
	if _, err := s.BindLineGroup(ctx, appID, best.ID); err != nil {
		return nil, err
	}
	return &AppGroupBinding{AppID: appID, NodeGroup: best.Name, Auto: true,
		Reason: fmt.Sprintf("auto: exclusive bind to %s (%d alive nodes)", best.Name, best.AliveCount)}, nil
}

// AutoBindAllGroups 批量为所有 APP 自动绑定最优分组 (控制台「一键绑定」用)。
func (s *Store) AutoBindAllGroups(ctx context.Context, offlineAfterSec int) ([]AppGroupBinding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM apps WHERE status='active'`)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := make([]AppGroupBinding, 0, len(ids))
	for _, id := range ids {
		b, err := s.AutoBindGroup(ctx, id, offlineAfterSec)
		if err != nil {
			if errors.Is(err, ErrGroupTaken) {
				continue // 没有空闲线路组, 跳过
			}
			return nil, err
		}
		out = append(out, *b)
	}
	return out, nil
}

// NodeGroupAuto 按节点自身地域推导其自动分组名 (与 ListGroups 的聚合规则一致)。
func (s *Store) NodeGroupAuto(ctx context.Context, nodeID int64) (string, error) {
	var country, region sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT country, region FROM nodes WHERE id=?`, nodeID).
		Scan(&country, &region)
	if err != nil {
		return "", err
	}
	c := country.String
	if c == "" {
		c = "ZZ"
	}
	r := region.String
	if r == "" {
		r = "unknown"
	}
	return c + "-" + r, nil
}

// NodesByProvince 按来源省份选择节点: 优先该省节点 + 默认节点,
// 无省份匹配时仅返回默认节点; 都不存在时回退全部健康节点。
// provinceGroup 非空时限定在专属线路组内。
func (s *Store) NodesByProvince(ctx context.Context, province string, offlineAfterSec int, onlyGroup string) ([]Node, string, error) {
	where := `status='online' AND last_seen > NOW() - INTERVAL ? SECOND`
	args := []any{offlineAfterSec}
	if onlyGroup != "" {
		where += ` AND CONCAT(IFNULL(NULLIF(country,''),'ZZ'),'-',IFNULL(NULLIF(region,''),'unknown'))=?`
		args = append(args, onlyGroup)
	}
	// 1) 省份节点 + 默认节点
	if province != "" {
		q := `SELECT ` + nodeColumns + ` FROM nodes WHERE ` + where +
			` AND (province=? OR is_default=1 OR node_role='default')
			ORDER BY (province=?) DESC, is_default DESC, load_pct ASC, weight DESC`
		// 参数顺序 = SQL 中 ? 出现顺序: 先 nodeColumns 的 alive 窗口, 再 where 的窗口, 最后条件值
		a := append([]any{offlineAfterSec}, args...)
		a = append(a, province, province)
		nodes, err := scanNodesQuery(ctx, s, q, a...)
		if err != nil {
			return nil, "", err
		}
		if len(nodes) > 0 {
			return nodes, "province+" + province, nil
		}
	}
	// 2) 仅默认节点
	q := `SELECT ` + nodeColumns + ` FROM nodes WHERE ` + where +
		` AND (is_default=1 OR node_role='default') ORDER BY load_pct ASC, weight DESC`
	a := append([]any{offlineAfterSec}, args...)
	nodes, err := scanNodesQuery(ctx, s, q, a...)
	if err != nil {
		return nil, "", err
	}
	if len(nodes) > 0 {
		return nodes, "default", nil
	}
	// 3) 回退: 该组/全部健康节点 (不含备用节点)
	// 注意: 这里不能用上面带 province 条件的 a, 本 SQL 没有 province 占位符
	q = `SELECT ` + nodeColumns + ` FROM nodes WHERE ` + where +
		` AND node_role<>'backup' ORDER BY load_pct ASC, weight DESC`
	b := append([]any{offlineAfterSec}, args...)
	nodes, err = scanNodesQuery(ctx, s, q, b...)
	return nodes, "fallback", err
}

func scanNodesQuery(ctx context.Context, s *Store, q string, args ...any) ([]Node, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// GetGroupBinding 查询 APP 当前绑定。
func (s *Store) GetGroupBinding(ctx context.Context, appID int64) (*AppGroupBinding, error) {
	var b AppGroupBinding
	err := s.db.QueryRowContext(ctx, `SELECT app_id,node_group,reason,auto,
		DATE_FORMAT(bound_at,'%Y-%m-%d %H:%i:%s') FROM app_group_bindings WHERE app_id=?`, appID).
		Scan(&b.AppID, &b.NodeGroup, &b.Reason, &b.Auto, &b.BoundAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// NodesInGroup 取线路组下的健康节点 (供调度按组过滤, 空分组回退全部)。
//
// 组成员关系以 nodes.node_group 为准 —— 这与 line_groups 的统计口径
// (LEFT JOIN nodes n ON n.node_group = g.name) 和「归组」按钮写入的字段一致。
//
// 旧版本这里按 CONCAT(country,'-',region) 匹配组名, 只对自动聚合出来的
// 「CN-华南」这类组名生效; 用户在控制台自建的组名 (如「华南-游戏A」) 永远匹配不到,
// 表现为调度「成功但下发 0 个节点」。现在优先按 node_group 精确匹配,
// 未命中再回退旧口径, 兼容历史数据。
func (s *Store) NodesInGroup(ctx context.Context, group string, offlineAfterSec int) ([]Node, error) {
	if strings.TrimSpace(group) == "" {
		return s.ListNodes(ctx, true, durationFromSec(offlineAfterSec))
	}
	q := `SELECT ` + nodeColumns + ` FROM nodes WHERE status='online'
		AND node_group=?
		AND last_seen > NOW() - INTERVAL ? SECOND
		ORDER BY load_pct ASC, weight DESC`
	out, err := scanNodesQuery(ctx, s, q, offlineAfterSec, group, offlineAfterSec)
	if err != nil {
		return nil, err
	}
	if len(out) > 0 {
		return out, nil
	}
	// 回退: 组名形如 <country>-<region> 的历史自动分组
	legacy := `SELECT ` + nodeColumns + ` FROM nodes WHERE status='online'
		AND CONCAT(IFNULL(NULLIF(country,''),'ZZ'),'-',IFNULL(NULLIF(region,''),'unknown'))=?
		AND last_seen > NOW() - INTERVAL ? SECOND
		ORDER BY load_pct ASC, weight DESC`
	return scanNodesQuery(ctx, s, legacy, offlineAfterSec, group, offlineAfterSec)
}
