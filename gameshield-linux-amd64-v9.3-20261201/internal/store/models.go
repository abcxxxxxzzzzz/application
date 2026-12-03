// Package store 封装 MySQL 数据访问 (Repository 层)。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"gameshield/internal/config"
)

// Store 数据库访问入口。
type Store struct{ db *sql.DB }

// Open 打开连接池并校验连通性 (fail fast)。
func Open(cfg config.MySQLConfig) (*Store, error) {
	db, err := sql.Open("mysql", cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("store: open mysql: %w", err)
	}
	db.SetMaxOpenConns(cfg.MaxOpenConns)
	if cfg.MaxOpenConns <= 0 {
		db.SetMaxOpenConns(20)
	}
	db.SetMaxIdleConns(cfg.MaxIdleConns)
	if cfg.MaxIdleConns <= 0 {
		db.SetMaxIdleConns(5)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("store: ping mysql: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) DB() *sql.DB  { return s.db }

// ErrNotFound 统一未找到错误。
var ErrNotFound = errors.New("store: not found")

// requireExists RowsAffected 为 0 时的兜底判断。
// MySQL 的 UPDATE 在「新值与旧值完全相同」时不计数, 所以 0 不等于不存在;
// 这里再查一次主键确认, 只有真的没这行才返回 ErrNotFound。
// 正常情况 (DSN 已带 clientFoundRows) 走不到这里。
func (s *Store) requireExists(ctx context.Context, table string, id int64) error {
	// table 只来自代码常量, 不接受外部输入
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM `+table+` WHERE id=?`, id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------------
// 领域模型
// ---------------------------------------------------------------------

// App 多APP租户。
type App struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	AppKey             string `json:"app_key"`
	AppSecret          string `json:"app_secret"`
	AppSecretPrev      string `json:"app_secret_prev,omitempty"`
	SecretRotatedAt    string `json:"secret_rotated_at,omitempty"`
	Salt               string `json:"salt"`
	NodeGroup          string `json:"node_group"`
	BandwidthQuotaMbps int    `json:"bandwidth_quota_mbps"`
	QPSQuota           int    `json:"qps_quota"`
	Status             string `json:"status"`
	CreatedAt          string `json:"created_at"`
}

// ForwardRule 转发规则。
type ForwardRule struct {
	ID              int64  `json:"id"`
	AppID           int64  `json:"app_id"`
	ServiceID       string `json:"service_id"`
	Protocol        string `json:"protocol"`
	ListenPort      int    `json:"listen_port"`
	OriginIP        string `json:"origin_ip"`
	OriginPort      int    `json:"origin_port"`
	PassthroughMode string `json:"passthrough_mode"`
	Enabled         bool   `json:"enabled"`
	AppKey          string `json:"app_key,omitempty"`
}

// Node 自管边缘节点 (SDK 节点)。
// NodeRole 决定调度优先级:
//
//	primary = 大区主节点 (阿里云 GA 回源 / 直连), 正常流量优先
//	default = 默认节点, 该大区无节点时兜底
//	backup  = 备用节点 (自购云服务器), 仅当主线路全部不可用时切换
type Node struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Region       string `json:"region"`
	Area         string `json:"area"` // 所属大区 (华北/华东/华南/华中/西南/西北/东北/港澳台/海外)
	Country      string `json:"country"`
	PublicIP     string `json:"public_ip"`
	TCPPort      int    `json:"tcp_port"`
	UDPPort      int    `json:"udp_port"`
	ISP          string `json:"isp"`
	NodeGroup    string `json:"node_group"`
	Province     string `json:"province"`   // 覆盖省份 (如 广东/浙江)
	City         string `json:"city"`       // 所在城市 (如 深圳/杭州)
	IsDefault    bool   `json:"is_default"` // 默认节点: 无大区/省份匹配时兜底下发
	NodeRole     string `json:"node_role"`  // primary / default / backup
	Weight       int    `json:"weight"`
	LoadPct      int    `json:"load_pct"`
	Status       string `json:"status"`       // 管理状态
	Availability int    `json:"availability"` // 计算可用率
	LastSeen     string `json:"last_seen"`
	Alive        bool   `json:"alive"` // 心跳是否新鲜
	// SeenAgoSec 距上次心跳的秒数。
	// 界面上的 last_seen 用的是数据库服务器时区, 与运维本机可能差几个小时,
	// 光看时间字符串容易误判「心跳很新却显示离线」。这个字段是无时区歧义的相对值。
	SeenAgoSec int64 `json:"seen_ago_sec"`
}

// CountryACL 国家访问控制。
type CountryACL struct {
	ID        int64  `json:"id"`
	AppID     int64  `json:"app_id"`
	ServiceID string `json:"service_id"`
	Mode      string `json:"mode"` // allow / deny
	Countries string `json:"countries"`
	Enabled   bool   `json:"enabled"`
	Note      string `json:"note"`
	CreatedAt string `json:"created_at"`
}

// IPBlacklist IP/CIDR 黑名单。
type IPBlacklist struct {
	ID         int64  `json:"id"`
	IPCIDR     string `json:"ip_cidr"`
	AppID      int64  `json:"app_id"`
	Reason     string `json:"reason"`
	Detail     string `json:"detail"`
	SourceNode int64  `json:"source_node"`
	BannedAt   string `json:"banned_at"`
	ExpiresAt  string `json:"expires_at"`
	Enabled    bool   `json:"enabled"`
}

// CCPolicy CC 限流策略。
type CCPolicy struct {
	ID          int64  `json:"id"`
	AppID       int64  `json:"app_id"`
	ServiceID   string `json:"service_id"`
	WindowSec   int    `json:"window_sec"`
	MaxRequests int    `json:"max_requests"`
	Action      string `json:"action"` // reject / ban
	BanMinutes  int    `json:"ban_minutes"`
	Enabled     bool   `json:"enabled"`
	Note        string `json:"note"`
}

// RequestLog 请求链路日志 (含回源信息)。
type RequestLog struct {
	TraceID             string `json:"trace_id"`
	NodeID              int64  `json:"node_id"`
	AppID               int64  `json:"app_id"`
	ServiceID           string `json:"service_id"`
	Protocol            string `json:"protocol"`
	ClientIP            string `json:"client_ip"`
	Country             string `json:"country"`
	ClientPort          int    `json:"client_port"`
	ConnectedAt         string `json:"connected_at"`
	AuthResult          string `json:"auth_result"`
	CountryResult       string `json:"country_result"`
	CCResult            string `json:"cc_result"`
	UpstreamIP          string `json:"upstream_ip"`
	UpstreamPort        int    `json:"upstream_port"`
	UpstreamMode        string `json:"upstream_mode"`
	UpstreamConnected   bool   `json:"upstream_connected"`
	UpstreamConnectMS   int    `json:"upstream_connect_ms"`
	UpstreamFirstByteMS int    `json:"upstream_first_byte_ms"` // 源站首字节耗时 (TTFB)
	UpstreamStatus      int    `json:"upstream_status"`        // 回源 HTTP 状态码, 非 HTTP 为 0
	BytesIn             int64  `json:"bytes_in"`
	BytesOut            int64  `json:"bytes_out"`
	Status              string `json:"status"`
	CloseReason         string `json:"close_reason"`
	DurationMS          int64  `json:"duration_ms"`
	Detail              string `json:"detail"` // JSON 文本
}

// APICallLog 接口调用日志 (每次 HTTP 请求一条)。
type APICallLog struct {
	TraceID    string `json:"trace_id"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Query      string `json:"query"`
	Status     int    `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	ClientIP   string `json:"client_ip"`
	Source     string `json:"source"`
	ReqBody    string `json:"req_body"`
	RespBody   string `json:"resp_body"`
	Error      string `json:"error"`
	CalledAt   string `json:"called_at"`
}

// APICallFilter 接口调用日志查询条件。
type APICallFilter struct {
	Path, Method, Status, ClientIP, Source, Start, End string
	Limit                                              int
}

// TrafficStat 流量统计。
type TrafficStat struct {
	NodeID       int64 `json:"node_id"`
	AppID        int64 `json:"app_id"`
	Connections  int64 `json:"connections"`
	NewConns     int64 `json:"new_conns"`
	BytesIn      int64 `json:"bytes_in"`
	BytesOut     int64 `json:"bytes_out"`
	BlockedCount int64 `json:"blocked_count"`
}

// SecurityEvent 安全事件。
type SecurityEvent struct {
	ID        int64  `json:"id"`
	AppID     int64  `json:"app_id"`
	SrcIP     string `json:"src_ip"`
	NodeID    int64  `json:"node_id"`
	EventType string `json:"event_type"`
	Detail    string `json:"detail"`
	CreatedAt string `json:"created_at"`
}

// ---------------------------------------------------------------------
// Apps 租户
// ---------------------------------------------------------------------

// SecretsMap 返回全部活跃租户的 AppKey->AppSecret (含上一代)。
func (s *Store) SecretsMap(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT app_key, app_secret, IFNULL(app_secret_prev,'') FROM apps WHERE status='active'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[string]string)
	for rows.Next() {
		var key, secret, prev string
		if err := rows.Scan(&key, &secret, &prev); err != nil {
			return nil, err
		}
		m[key] = secret
		if prev != "" {
			m[key+"#prev"] = prev
		}
	}
	return m, rows.Err()
}

// ListApps 列出租户。
func (s *Store) ListApps(ctx context.Context) ([]App, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,app_key,app_secret,IFNULL(app_secret_prev,''),
		IFNULL(DATE_FORMAT(secret_rotated_at,'%Y-%m-%d %H:%i'),''),salt,node_group,
		bandwidth_quota_mbps,qps_quota,status,DATE_FORMAT(created_at,'%Y-%m-%d %H:%i')
		FROM apps ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		var a App
		if err := rows.Scan(&a.ID, &a.Name, &a.AppKey, &a.AppSecret, &a.AppSecretPrev,
			&a.SecretRotatedAt, &a.Salt, &a.NodeGroup, &a.BandwidthQuotaMbps,
			&a.QPSQuota, &a.Status, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CreateApp 创建租户。
func (s *Store) CreateApp(ctx context.Context, a *App) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO apps
		(name,app_key,app_secret,salt,node_group,bandwidth_quota_mbps,qps_quota)
		VALUES (?,?,?,?,?,?,?)`,
		a.Name, a.AppKey, a.AppSecret, a.Salt, a.NodeGroup,
		a.BandwidthQuotaMbps, a.QPSQuota)
	if err != nil {
		return err
	}
	a.ID, _ = res.LastInsertId()
	return nil
}

// RotateSecret 双密钥平滑轮换。
func (s *Store) RotateSecret(ctx context.Context, id int64, newSecret string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET
		app_secret_prev=app_secret, app_secret=?, secret_rotated_at=NOW() WHERE id=?`, newSecret, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAppStatus 启用/停用租户。
func (s *Store) SetAppStatus(ctx context.Context, id int64, status string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET status=? WHERE id=?`, status, id)
	if err != nil {
		return err
	}
	// 重复点「启用」时状态没变化, 不能因此报不存在
	if n, _ := res.RowsAffected(); n == 0 {
		return s.requireExists(ctx, "apps", id)
	}
	return nil
}

// DeleteApp 删除租户 (级联规则与策略)。
func (s *Store) DeleteApp(ctx context.Context, id int64) error {
	// 先释放独占线路组与绑定 (放在事务外并忽略错误, 兼容尚未执行 v4/v5 迁移的旧库)
	_, _ = s.db.ExecContext(ctx, `UPDATE line_groups SET app_id=NULL WHERE app_id=?`, id)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM app_group_bindings WHERE app_id=?`, id)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM app_terminals WHERE app_id=?`, id)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM forward_rules WHERE app_id=?`,
		`DELETE FROM country_acl WHERE app_id=?`,
		`DELETE FROM ip_blacklist WHERE app_id=?`,
		`DELETE FROM cc_policies WHERE app_id=?`,
		`DELETE FROM apps WHERE id=?`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ---------------------------------------------------------------------
// ForwardRules 路由表
// ---------------------------------------------------------------------

// ListRules 列出规则 (appID=0 全部)。
func (s *Store) ListRules(ctx context.Context, appID int64, onlyEnabled bool) ([]ForwardRule, error) {
	q := `SELECT r.id,r.app_id,r.service_id,r.protocol,r.listen_port,r.origin_ip,r.origin_port,
		r.passthrough_mode,r.enabled,IFNULL(a.app_key,'')
		FROM forward_rules r LEFT JOIN apps a ON a.id=r.app_id WHERE 1=1`
	var args []any
	if appID > 0 {
		q += ` AND r.app_id=?`
		args = append(args, appID)
	}
	if onlyEnabled {
		q += ` AND r.enabled=1`
	}
	q += ` ORDER BY r.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ForwardRule
	for rows.Next() {
		var r ForwardRule
		if err := rows.Scan(&r.ID, &r.AppID, &r.ServiceID, &r.Protocol, &r.ListenPort,
			&r.OriginIP, &r.OriginPort, &r.PassthroughMode, &r.Enabled, &r.AppKey); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateRule / UpdateRule / DeleteRule 规则 CRUD。
func (s *Store) CreateRule(ctx context.Context, r *ForwardRule) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO forward_rules
		(app_id,service_id,protocol,listen_port,origin_ip,origin_port,passthrough_mode,enabled)
		VALUES (?,?,?,?,?,?,?,?)`,
		r.AppID, r.ServiceID, r.Protocol, r.ListenPort, r.OriginIP, r.OriginPort,
		r.PassthroughMode, r.Enabled)
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) UpdateRule(ctx context.Context, r *ForwardRule) error {
	res, err := s.db.ExecContext(ctx, `UPDATE forward_rules SET
		service_id=?,protocol=?,listen_port=?,origin_ip=?,origin_port=?,passthrough_mode=?,enabled=?
		WHERE id=? AND app_id=?`,
		r.ServiceID, r.Protocol, r.ListenPort, r.OriginIP, r.OriginPort,
		r.PassthroughMode, r.Enabled, r.ID, r.AppID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		if qerr := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM forward_rules WHERE id=? AND app_id=?`,
			r.ID, r.AppID).Scan(&exists); qerr != nil {
			return qerr
		}
		if exists == 0 {
			return ErrNotFound
		}
	}
	return nil
}

func (s *Store) DeleteRule(ctx context.Context, id, appID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM forward_rules WHERE id=? AND app_id=?`, id, appID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------------
// Nodes 节点 + 心跳
// ---------------------------------------------------------------------

// nodeColumns 节点统一查询列 (顺序与 scanNode 严格对应)。
// 只含 1 个 ? 占位符: alive 判定的离线窗口秒数
// (seen_ago_sec 用 TIMESTAMPDIFF 无参数)。
const nodeColumns = `id,name,region,area,country,public_ip,tcp_port,udp_port,isp,node_group,
	province,city,is_default,node_role,weight,load_pct,status,availability,IFNULL(last_seen,''),
	IFNULL(last_seen > NOW() - INTERVAL ? SECOND, FALSE) AS alive,
	IFNULL(TIMESTAMPDIFF(SECOND, last_seen, NOW()), -1) AS seen_ago_sec`

// scanNode 统一扫描节点行。
func scanNode(rows *sql.Rows) (Node, error) {
	var n Node
	err := rows.Scan(&n.ID, &n.Name, &n.Region, &n.Area, &n.Country, &n.PublicIP, &n.TCPPort,
		&n.UDPPort, &n.ISP, &n.NodeGroup, &n.Province, &n.City, &n.IsDefault, &n.NodeRole,
		&n.Weight, &n.LoadPct, &n.Status, &n.Availability, &n.LastSeen, &n.Alive, &n.SeenAgoSec)
	if n.NodeRole == "" {
		n.NodeRole = "primary"
	}
	return n, err
}

// ListNodes 列出节点 (onlyAlive 仅返回心跳新鲜的在线节点)。
func (s *Store) ListNodes(ctx context.Context, onlyAlive bool, offlineAfter time.Duration) ([]Node, error) {
	q := `SELECT ` + nodeColumns + ` FROM nodes`
	// nodeColumns 里有 1 个占位符 (alive 判定所用离线窗口)
	args := []any{int(offlineAfter.Seconds())}
	if onlyAlive {
		q += ` WHERE status='online' AND last_seen > NOW() - INTERVAL ? SECOND`
		args = append(args, int(offlineAfter.Seconds()))
	}
	q += ` ORDER BY load_pct ASC, weight DESC`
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

// NodeByID 按 ID 取单个节点。
func (s *Store) NodeByID(ctx context.Context, id int64, offlineAfter time.Duration) (*Node, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+nodeColumns+` FROM nodes WHERE id=?`,
		int(offlineAfter.Seconds()), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, ErrNotFound
	}
	n, err := scanNode(rows)
	if err != nil {
		return nil, err
	}
	return &n, rows.Err()
}

// CreateNode 新增节点。
func (s *Store) CreateNode(ctx context.Context, n *Node) error {
	if n.NodeRole == "" {
		n.NodeRole = "primary"
	}
	if n.IsDefault && n.NodeRole == "primary" {
		n.NodeRole = "default"
	}
	if n.Area == "" {
		n.Area = AreaOfNode(n.Area, n.Province)
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO nodes
		(name,region,area,country,public_ip,tcp_port,udp_port,isp,node_group,province,city,
		 is_default,node_role,weight)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		n.Name, n.Region, n.Area, n.Country, n.PublicIP, n.TCPPort, n.UDPPort,
		n.ISP, n.NodeGroup, n.Province, n.City, n.IsDefault, n.NodeRole, n.Weight)
	if err != nil {
		return err
	}
	n.ID, _ = res.LastInsertId()
	// 线路组随节点自动登记 (不分配 APP, 等待租户独占绑定)
	if n.NodeGroup != "" {
		_, _ = s.db.ExecContext(ctx, `INSERT IGNORE INTO line_groups (name,province,area,description)
			VALUES (?,?,?,'auto-created from node')`, n.NodeGroup, n.Province, n.Area)
		if n.Province != "" || n.Area != "" {
			_, _ = s.db.ExecContext(ctx, `UPDATE line_groups SET
				province=IF(province='',?,province), area=IF(area='',?,area)
				WHERE name=?`, n.Province, n.Area, n.NodeGroup)
		}
	}
	return nil
}

// UpdateNode 修改节点。
func (s *Store) UpdateNode(ctx context.Context, n *Node) error {
	if n.NodeRole == "" {
		n.NodeRole = "primary"
	}
	if n.Area == "" {
		n.Area = AreaOfNode(n.Area, n.Province)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET
		name=?,region=?,area=?,country=?,public_ip=?,tcp_port=?,udp_port=?,isp=?,node_group=?,
		province=?,city=?,is_default=?,node_role=?,weight=?,status=? WHERE id=?`,
		n.Name, n.Region, n.Area, n.Country, n.PublicIP, n.TCPPort, n.UDPPort, n.ISP,
		n.NodeGroup, n.Province, n.City, n.IsDefault, n.NodeRole, n.Weight, n.Status, n.ID)
	if err != nil {
		return err
	}
	if n2, _ := res.RowsAffected(); n2 == 0 {
		return s.requireExists(ctx, "nodes", n.ID)
	}
	return nil
}

// DeleteNode 删除节点。
func (s *Store) DeleteNode(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, id)
	return err
}

// NodeStatusOnHeartbeat 心跳到达后节点应处于的状态。
//
// status 有三个取值:
//   - online  : 正常在线
//   - offline : SweepOffline 因心跳超时置的, 节点恢复心跳后必须改回 online
//   - drain   : 管理员手动置的「排空中」, 心跳不应覆盖
//
// 空字符串按 offline 处理 (恢复为 online), 与 SQL 的 IF 表达式保持一致。
func NodeStatusOnHeartbeat(current string) string {
	switch current {
	case "online", "drain":
		return current
	default: // offline / 空值 / 未知值
		return "online"
	}
}

// Heartbeat 节点心跳: 更新 last_seen/负载/在线状态, 写入健康样本。
//
// 注意 1: 依赖 DSN 的 clientFoundRows=true (由 config 层强制注入),
// 否则 load_pct 没变化时 RowsAffected 为 0, 会被误判成「节点不存在」。
//
// 注意 2: 必须把 status 从 offline 恢复成 online。
// status 是「管理状态」, 由 SweepOffline 置为 offline 后, 如果没有恢复路径,
// 节点就永远显示离线 (心跳只更新 last_seen, 不碰 status)。
// drain 是管理员手动置的「排空中」, 不能被心跳覆盖, 所以只恢复 offline。
func (s *Store) Heartbeat(ctx context.Context, nodeID int64, load int, conns, newConns, rps int, cpu, mem, latency, blocked int) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET last_seen=NOW(), load_pct=?,
		 status=IF(status='drain','drain','online')
		 WHERE id=?`,
		load, nodeID)
	if err != nil {
		return err
	}
	// 兜底: 万一 DSN 没带上 clientFoundRows, 这里再确认一次存在性,
	// 避免「负载没变」被当成节点不存在。
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		if qerr := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE id=?`, nodeID).Scan(&exists); qerr != nil {
			return qerr
		}
		if exists == 0 {
			return ErrNotFound
		}
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO node_health_samples
		(node_id,connections,new_conns,rps,cpu_pct,mem_pct,latency_ms,blocked)
		VALUES (?,?,?,?,?,?,?,?)`, nodeID, conns, newConns, rps, cpu, mem, latency, blocked)
	return err
}

// SweepOffline 将超时未心跳的节点标记为离线并刷新可用率。
//
// 只处理 status='online' 的行: 已经是 offline 的行不需要重复处理,
// 'drain' 是管理员手动置的, 不能被自动改写。
func (s *Store) SweepOffline(ctx context.Context, offlineAfter time.Duration) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET status='offline', availability=0
		WHERE status='online' AND (last_seen IS NULL OR last_seen < NOW() - INTERVAL ? SECOND)`,
		int(offlineAfter.Seconds()))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GAEndpoint 阿里云 GA 加速接入点 (主用线路的逻辑节点)。
// 玩家连接 GA 加速 IP, GA 按端口映射回源到 BackendNodeID 对应的 SDK 节点。
// 一个 GA 入口可配置多个监听端口 (Ports), 全部汇聚到同一个回源节点。
type GAEndpoint struct {
	ID            int64           `json:"id"`
	Name          string          `json:"name"`
	AcceleratorID string          `json:"accelerator_id"`
	Region        string          `json:"region"`
	Area          string          `json:"area"` // 覆盖大区
	Country       string          `json:"country"`
	PublicIP      string          `json:"public_ip"`
	TCPPort       int             `json:"tcp_port"` // 兼容字段: 首个 TCP 端口
	UDPPort       int             `json:"udp_port"` // 兼容字段: 首个 UDP 端口
	BackendNodeID int64           `json:"backend_node_id"`
	NodeGroup     string          `json:"node_group"`
	Weight        int             `json:"weight"`
	LoadPct       int             `json:"load_pct"` // 继承后端节点负载
	Enabled       bool            `json:"enabled"`
	BackendAlive  bool            `json:"backend_alive"` // 后端节点心跳是否新鲜
	Ports         []GAPortMapping `json:"ports"`         // 多端口映射
}

// GAPortMapping GA 监听端口 -> 业务 ServiceID 映射。
// ServiceID 为空表示该端口对任意业务可用 (通配)。
type GAPortMapping struct {
	ID         int64  `json:"id"`
	EndpointID int64  `json:"endpoint_id"`
	ServiceID  string `json:"service_id"`
	Protocol   string `json:"protocol"` // tcp / udp
	ListenPort int    `json:"listen_port"`
	Enabled    bool   `json:"enabled"`
}

const gaSelect = `SELECT g.id,g.name,g.accelerator_id,g.region,g.area,g.country,g.public_ip,
	g.tcp_port,g.udp_port,g.backend_node_id,g.node_group,g.weight,
	IFNULL(n.load_pct,0),g.enabled,
	IFNULL((n.status='online' AND n.last_seen > NOW() - INTERVAL ? SECOND), FALSE)
	FROM ga_endpoints g LEFT JOIN nodes n ON n.id=g.backend_node_id`

func scanGA(rows *sql.Rows) (GAEndpoint, error) {
	var g GAEndpoint
	err := rows.Scan(&g.ID, &g.Name, &g.AcceleratorID, &g.Region, &g.Area, &g.Country, &g.PublicIP,
		&g.TCPPort, &g.UDPPort, &g.BackendNodeID, &g.NodeGroup, &g.Weight,
		&g.LoadPct, &g.Enabled, &g.BackendAlive)
	return g, err
}

// ListGAEndpoints 列出全部 GA 接入点 (含后端健康状态与端口映射)。
func (s *Store) ListGAEndpoints(ctx context.Context, offlineAfter time.Duration) ([]GAEndpoint, error) {
	rows, err := s.db.QueryContext(ctx, gaSelect+` ORDER BY g.id DESC`, int(offlineAfter.Seconds()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GAEndpoint
	for rows.Next() {
		g, err := scanGA(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.attachPorts(ctx, out)
}

// ListHealthyGAEndpoints 仅返回已启用且后端节点心跳新鲜的 GA 接入点 (供调度使用)。
func (s *Store) ListHealthyGAEndpoints(ctx context.Context, offlineAfter time.Duration) ([]GAEndpoint, error) {
	q := gaSelect + ` WHERE g.enabled=1 AND n.status='online'
		AND n.last_seen > NOW() - INTERVAL ? SECOND ORDER BY n.load_pct ASC, g.weight DESC`
	sec := int(offlineAfter.Seconds())
	rows, err := s.db.QueryContext(ctx, q, sec, sec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GAEndpoint
	for rows.Next() {
		g, err := scanGA(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.attachPorts(ctx, out)
}

// GAEndpointByID 按 ID 取单个 GA 入口。
func (s *Store) GAEndpointByID(ctx context.Context, id int64, offlineAfter time.Duration) (*GAEndpoint, error) {
	rows, err := s.db.QueryContext(ctx, gaSelect+` WHERE g.id=?`, int(offlineAfter.Seconds()), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, ErrNotFound
	}
	g, err := scanGA(rows)
	if err != nil {
		return nil, err
	}
	list := []GAEndpoint{g}
	if err := s.attachPorts(ctx, list); err != nil {
		return nil, err
	}
	return &list[0], nil
}

// CreateGAEndpoint 新增 GA 接入点 (含多端口映射)。
func (s *Store) CreateGAEndpoint(ctx context.Context, g *GAEndpoint) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO ga_endpoints
		(name,accelerator_id,region,area,country,public_ip,tcp_port,udp_port,
		 backend_node_id,node_group,weight,enabled)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.Name, g.AcceleratorID, g.Region, g.Area, g.Country, g.PublicIP, g.TCPPort, g.UDPPort,
		g.BackendNodeID, g.NodeGroup, g.Weight, g.Enabled)
	if err != nil {
		return err
	}
	g.ID, _ = res.LastInsertId()
	return s.ReplaceGAPortMappings(ctx, g.ID, normalizePorts(g))
}

// UpdateGAEndpoint 修改 GA 接入点 (含多端口映射全量替换)。
func (s *Store) UpdateGAEndpoint(ctx context.Context, g *GAEndpoint) error {
	res, err := s.db.ExecContext(ctx, `UPDATE ga_endpoints SET
		name=?,accelerator_id=?,region=?,area=?,country=?,public_ip=?,tcp_port=?,udp_port=?,
		backend_node_id=?,node_group=?,weight=?,enabled=? WHERE id=?`,
		g.Name, g.AcceleratorID, g.Region, g.Area, g.Country, g.PublicIP, g.TCPPort, g.UDPPort,
		g.BackendNodeID, g.NodeGroup, g.Weight, g.Enabled, g.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.requireExists(ctx, "ga_endpoints", g.ID)
	}
	if g.Ports != nil {
		return s.ReplaceGAPortMappings(ctx, g.ID, normalizePorts(g))
	}
	return nil
}

// normalizePorts 端口映射归一化: 显式 Ports 优先, 否则由 tcp_port/udp_port 生成通配映射。
func normalizePorts(g *GAEndpoint) []GAPortMapping {
	if len(g.Ports) > 0 {
		out := make([]GAPortMapping, 0, len(g.Ports))
		for _, p := range g.Ports {
			if p.ListenPort <= 0 || p.ListenPort > 65535 {
				continue
			}
			if p.Protocol != "udp" {
				p.Protocol = "tcp"
			}
			p.EndpointID = g.ID
			out = append(out, p)
		}
		return out
	}
	var out []GAPortMapping
	if g.TCPPort > 0 {
		out = append(out, GAPortMapping{EndpointID: g.ID, Protocol: "tcp", ListenPort: g.TCPPort, Enabled: true})
	}
	if g.UDPPort > 0 {
		out = append(out, GAPortMapping{EndpointID: g.ID, Protocol: "udp", ListenPort: g.UDPPort, Enabled: true})
	}
	return out
}

// DeleteGAEndpoint 删除 GA 接入点。
func (s *Store) DeleteGAEndpoint(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ga_endpoints WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------------
// 策略 (国家 ACL / IP 黑名单 / CC)
// ---------------------------------------------------------------------

// ListCountryACL 列出国家 ACL。
func (s *Store) ListCountryACL(ctx context.Context) ([]CountryACL, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,app_id,service_id,mode,countries,enabled,
		IFNULL(note,''),DATE_FORMAT(created_at,'%Y-%m-%d %H:%i') FROM country_acl ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CountryACL
	for rows.Next() {
		var p CountryACL
		if err := rows.Scan(&p.ID, &p.AppID, &p.ServiceID, &p.Mode, &p.Countries,
			&p.Enabled, &p.Note, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SaveCountryACL 新增/修改国家 ACL。
func (s *Store) SaveCountryACL(ctx context.Context, p *CountryACL) error {
	if p.ID > 0 {
		_, err := s.db.ExecContext(ctx, `UPDATE country_acl SET app_id=?,service_id=?,mode=?,
			countries=?,enabled=?,note=? WHERE id=?`,
			p.AppID, p.ServiceID, p.Mode, p.Countries, p.Enabled, p.Note, p.ID)
		return err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO country_acl
		(app_id,service_id,mode,countries,enabled,note) VALUES (?,?,?,?,?,?)`,
		p.AppID, p.ServiceID, p.Mode, p.Countries, p.Enabled, p.Note)
	if err != nil {
		return err
	}
	p.ID, _ = res.LastInsertId()
	return nil
}

// DeleteCountryACL 删除国家 ACL。
func (s *Store) DeleteCountryACL(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM country_acl WHERE id=?`, id)
	return err
}

// ListBlacklist 列出 IP 黑名单。
func (s *Store) ListBlacklist(ctx context.Context, limit int) ([]IPBlacklist, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,ip_cidr,app_id,reason,IFNULL(detail,''),
		IFNULL(source_node,0),DATE_FORMAT(banned_at,'%Y-%m-%d %H:%i:%s'),
		IFNULL(expires_at,''),enabled FROM ip_blacklist ORDER BY banned_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IPBlacklist
	for rows.Next() {
		var b IPBlacklist
		if err := rows.Scan(&b.ID, &b.IPCIDR, &b.AppID, &b.Reason, &b.Detail,
			&b.SourceNode, &b.BannedAt, &b.ExpiresAt, &b.Enabled); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// AddBlacklist 新增/续期黑名单 (幂等)。
func (s *Store) AddBlacklist(ctx context.Context, b *IPBlacklist, expire time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ip_blacklist
		(ip_cidr,app_id,reason,detail,source_node,expires_at,enabled)
		VALUES (?,?,?,?,?,?,1)
		ON DUPLICATE KEY UPDATE reason=VALUES(reason), detail=VALUES(detail),
		expires_at=VALUES(expires_at), banned_at=NOW(), enabled=1`,
		b.IPCIDR, b.AppID, b.Reason, b.Detail, b.SourceNode, expire)
	return err
}

// DeleteBlacklist 删除黑名单条目。
func (s *Store) DeleteBlacklist(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ip_blacklist WHERE id=?`, id)
	return err
}

// ListCCPolicies 列出 CC 策略。
func (s *Store) ListCCPolicies(ctx context.Context) ([]CCPolicy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,app_id,service_id,window_sec,max_requests,
		action,ban_minutes,enabled,IFNULL(note,'') FROM cc_policies ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CCPolicy
	for rows.Next() {
		var p CCPolicy
		if err := rows.Scan(&p.ID, &p.AppID, &p.ServiceID, &p.WindowSec, &p.MaxRequests,
			&p.Action, &p.BanMinutes, &p.Enabled, &p.Note); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SaveCCPolicy 新增/修改 CC 策略。
func (s *Store) SaveCCPolicy(ctx context.Context, p *CCPolicy) error {
	if p.ID > 0 {
		_, err := s.db.ExecContext(ctx, `UPDATE cc_policies SET app_id=?,service_id=?,window_sec=?,
			max_requests=?,action=?,ban_minutes=?,enabled=?,note=? WHERE id=?`,
			p.AppID, p.ServiceID, p.WindowSec, p.MaxRequests, p.Action, p.BanMinutes,
			p.Enabled, p.Note, p.ID)
		return err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO cc_policies
		(app_id,service_id,window_sec,max_requests,action,ban_minutes,enabled,note)
		VALUES (?,?,?,?,?,?,?,?)`,
		p.AppID, p.ServiceID, p.WindowSec, p.MaxRequests, p.Action, p.BanMinutes,
		p.Enabled, p.Note)
	if err != nil {
		return err
	}
	p.ID, _ = res.LastInsertId()
	return nil
}

// DeleteCCPolicy 删除 CC 策略。
func (s *Store) DeleteCCPolicy(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM cc_policies WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------------
// 日志与统计
// ---------------------------------------------------------------------

// InsertRequestLog 写入链路日志。
func (s *Store) InsertRequestLog(ctx context.Context, l *RequestLog) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO request_logs
		(trace_id,node_id,app_id,service_id,protocol,client_ip,country,client_port,
		connected_at,auth_result,country_result,cc_result,upstream_ip,upstream_port,
		upstream_mode,upstream_connected,upstream_connect_ms,upstream_first_byte_ms,
		upstream_status,bytes_in,bytes_out,status,close_reason,duration_ms,detail)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.TraceID, l.NodeID, l.AppID, l.ServiceID, l.Protocol, l.ClientIP, l.Country,
		l.ClientPort, l.ConnectedAt, l.AuthResult, l.CountryResult, l.CCResult,
		l.UpstreamIP, l.UpstreamPort, l.UpstreamMode, l.UpstreamConnected,
		l.UpstreamConnectMS, l.UpstreamFirstByteMS, l.UpstreamStatus,
		l.BytesIn, l.BytesOut, l.Status, l.CloseReason,
		l.DurationMS, l.Detail)
	return err
}

// LogFilter 链路日志查询条件。
type LogFilter struct {
	TraceID, AppID, ServiceID, IP, Country, NodeID, Status, Start, End string
	Limit                                                              int
}

// QueryRequestLogs 分页查询链路日志。
func (s *Store) QueryRequestLogs(ctx context.Context, f LogFilter) ([]RequestLog, error) {
	q := `SELECT trace_id,node_id,app_id,service_id,protocol,client_ip,country,client_port,
		DATE_FORMAT(connected_at,'%Y-%m-%d %H:%i:%s.%f'),auth_result,country_result,cc_result,
		upstream_ip,upstream_port,upstream_mode,upstream_connected,upstream_connect_ms,
		IFNULL(upstream_first_byte_ms,0),IFNULL(upstream_status,0),
		bytes_in,bytes_out,status,IFNULL(close_reason,''),duration_ms,IFNULL(detail,'')
		FROM request_logs WHERE 1=1`
	var args []any
	add := func(cond string, v any) { q += cond; args = append(args, v) }
	if f.TraceID != "" {
		add(` AND trace_id=?`, f.TraceID)
	}
	if f.AppID != "" {
		add(` AND app_id=?`, f.AppID)
	}
	if f.ServiceID != "" {
		add(` AND service_id=?`, f.ServiceID)
	}
	if f.IP != "" {
		add(` AND client_ip LIKE ?`, "%"+f.IP+"%")
	}
	if f.Country != "" {
		add(` AND country=?`, f.Country)
	}
	if f.NodeID != "" {
		add(` AND node_id=?`, f.NodeID)
	}
	if f.Status != "" {
		add(` AND status=?`, f.Status)
	}
	if f.Start != "" {
		add(` AND connected_at>=?`, f.Start)
	}
	if f.End != "" {
		add(` AND connected_at<=?`, f.End)
	}
	q += ` ORDER BY connected_at DESC LIMIT ?`
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	args = append(args, f.Limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RequestLog
	for rows.Next() {
		var l RequestLog
		if err := rows.Scan(&l.TraceID, &l.NodeID, &l.AppID, &l.ServiceID, &l.Protocol,
			&l.ClientIP, &l.Country, &l.ClientPort, &l.ConnectedAt, &l.AuthResult,
			&l.CountryResult, &l.CCResult, &l.UpstreamIP, &l.UpstreamPort, &l.UpstreamMode,
			&l.UpstreamConnected, &l.UpstreamConnectMS, &l.UpstreamFirstByteMS, &l.UpstreamStatus,
			&l.BytesIn, &l.BytesOut,
			&l.Status, &l.CloseReason, &l.DurationMS, &l.Detail); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// InsertAPICall 写入一条接口调用日志。
func (s *Store) InsertAPICall(ctx context.Context, l *APICallLog) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO api_call_logs
		(trace_id,method,path,query,status,duration_ms,client_ip,source,
		 req_body,resp_body,error,called_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.TraceID, l.Method, l.Path, l.Query, l.Status, l.DurationMS,
		l.ClientIP, l.Source, l.ReqBody, l.RespBody, l.Error, l.CalledAt)
	return err
}

// QueryAPICalls 分页查询接口调用日志。
func (s *Store) QueryAPICalls(ctx context.Context, f APICallFilter) ([]APICallLog, error) {
	q := `SELECT trace_id,method,path,query,status,duration_ms,client_ip,source,
		IFNULL(req_body,''),IFNULL(resp_body,''),error,
		DATE_FORMAT(called_at,'%Y-%m-%d %H:%i:%s.%f')
		FROM api_call_logs WHERE 1=1`
	var args []any
	add := func(cond string, v any) { q += cond; args = append(args, v) }
	if f.Path != "" {
		add(` AND path LIKE ?`, "%"+f.Path+"%")
	}
	if f.Method != "" {
		add(` AND method=?`, strings.ToUpper(f.Method))
	}
	if f.Status != "" {
		if n, err := strconv.Atoi(f.Status); err == nil {
			add(` AND status=?`, n)
		}
	}
	if f.ClientIP != "" {
		add(` AND client_ip LIKE ?`, "%"+f.ClientIP+"%")
	}
	if f.Source != "" {
		add(` AND source=?`, f.Source)
	}
	if f.Start != "" {
		add(` AND called_at>=?`, f.Start)
	}
	if f.End != "" {
		add(` AND called_at<=?`, f.End)
	}
	q += ` ORDER BY called_at DESC LIMIT ?`
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	args = append(args, f.Limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APICallLog
	for rows.Next() {
		var l APICallLog
		if err := rows.Scan(&l.TraceID, &l.Method, &l.Path, &l.Query, &l.Status,
			&l.DurationMS, &l.ClientIP, &l.Source, &l.ReqBody, &l.RespBody,
			&l.Error, &l.CalledAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// InsertStat / RecentStats / 安全事件。
func (s *Store) InsertStat(ctx context.Context, t *TrafficStat) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO traffic_stats
		(node_id,app_id,connections,new_conns,bytes_in,bytes_out,blocked_count)
		VALUES (?,?,?,?,?,?,?)`,
		t.NodeID, t.AppID, t.Connections, t.NewConns, t.BytesIn, t.BytesOut, t.BlockedCount)
	return err
}

func (s *Store) RecentStats(ctx context.Context, duration time.Duration) ([]map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT app_id,SUM(new_conns),SUM(bytes_in),SUM(bytes_out),
		SUM(blocked_count),MAX(connections),DATE_FORMAT(MAX(ts),'%Y-%m-%d %H:%i:%s')
		FROM traffic_stats WHERE ts > NOW() - INTERVAL ? MINUTE GROUP BY app_id`,
		int(duration.Minutes()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var appID, newConns, bytesIn, bytesOut, blocked, peak int64
		var last string
		if err := rows.Scan(&appID, &newConns, &bytesIn, &bytesOut, &blocked, &peak, &last); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"app_id": appID, "new_conns": newConns, "bytes_in": bytesIn,
			"bytes_out": bytesOut, "blocked": blocked, "peak_conns": peak, "last_ts": last,
		})
	}
	return out, rows.Err()
}

func (s *Store) InsertEvent(ctx context.Context, e *SecurityEvent) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO security_events (app_id,node_id,src_ip,event_type,detail)
		VALUES (?,?,?,?,?)`, e.AppID, e.NodeID, e.SrcIP, e.EventType, e.Detail)
	return err
}

func (s *Store) RecentEvents(ctx context.Context, limit int) ([]SecurityEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,IFNULL(app_id,0),IFNULL(node_id,0),src_ip,event_type,
		IFNULL(detail,''),DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s')
		FROM security_events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SecurityEvent
	for rows.Next() {
		var e SecurityEvent
		if err := rows.Scan(&e.ID, &e.AppID, &e.NodeID, &e.SrcIP, &e.EventType, &e.Detail, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EventBucket 聚合桶 (按类型或按 IP)。
type EventBucket struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// EventStats 安全事件聚合结果。
type EventStats struct {
	Total     int64         `json:"total"`
	LastHour  int64         `json:"last_hour"`
	Today     int64         `json:"today"`
	UniqueIPs int64         `json:"unique_ips"`
	ByType    []EventBucket `json:"by_type"`
	TopIPs    []EventBucket `json:"top_ips"`
}

// EventStats 按时间窗口聚合安全事件, 供大盘一次取全 (避免前端翻 200 条自己算)。
func (s *Store) EventStats(ctx context.Context, minutes int) (*EventStats, error) {
	if minutes <= 0 {
		minutes = 60
	}
	out := &EventStats{ByType: []EventBucket{}, TopIPs: []EventBucket{}}

	// 总量 / 近1小时 / 今日 / 独立 IP: 一条 SQL 出
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       IFNULL(SUM(created_at >= NOW() - INTERVAL 1 HOUR),0),
		       IFNULL(SUM(DATE(created_at) = CURDATE()),0),
		       COUNT(DISTINCT src_ip)
		FROM security_events`).Scan(&out.Total, &out.LastHour, &out.Today, &out.UniqueIPs)
	if err != nil {
		return nil, err
	}

	// 按类型 (窗口内)
	rows, err := s.db.QueryContext(ctx, `
		SELECT event_type, COUNT(*) AS c FROM security_events
		WHERE created_at >= NOW() - INTERVAL ? MINUTE
		GROUP BY event_type ORDER BY c DESC LIMIT 12`, minutes)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var b EventBucket
		if err := rows.Scan(&b.Key, &b.Count); err != nil {
			rows.Close()
			return nil, err
		}
		out.ByType = append(out.ByType, b)
	}
	rows.Close()

	// Top 攻击来源 IP (窗口内)
	rows, err = s.db.QueryContext(ctx, `
		SELECT src_ip, COUNT(*) AS c FROM security_events
		WHERE created_at >= NOW() - INTERVAL ? MINUTE AND src_ip <> ''
		GROUP BY src_ip ORDER BY c DESC LIMIT 10`, minutes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b EventBucket
		if err := rows.Scan(&b.Key, &b.Count); err != nil {
			return nil, err
		}
		out.TopIPs = append(out.TopIPs, b)
	}
	return out, rows.Err()
}
