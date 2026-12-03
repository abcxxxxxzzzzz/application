package store

// 全局异常通知: 配置 + 通知日志。

import (
	"context"
	"database/sql"
	"strings"
)

// AlertSettings 通知配置 (单行表)。
type AlertSettings struct {
	Enabled   bool   `json:"enabled"`
	BotToken  string `json:"bot_token"`
	ChatID    string `json:"chat_id"`
	MinLevel  string `json:"min_level"` // info / warning / critical
	Types     string `json:"types"`     // 逗号分隔; 空 = 全部异常
	UpdatedAt string `json:"updated_at"`
}

// AlertLog 一条异常通知记录。
type AlertLog struct {
	ID       int64  `json:"id"`
	TS       string `json:"ts"`
	Level    string `json:"level"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	AppID    int64  `json:"app_id"`
	NodeID   int64  `json:"node_id"`
	TGStatus string `json:"tg_status"` // pending / sent / skipped / failed
	TGError  string `json:"tg_error"`
}

// GetAlertSettings 读取通知配置; 未迁移的库返回默认配置。
func (s *Store) GetAlertSettings(ctx context.Context) (*AlertSettings, error) {
	a := &AlertSettings{MinLevel: "info"}
	err := s.db.QueryRowContext(ctx, `
		SELECT enabled,bot_token,chat_id,min_level,IFNULL(types,''),
			DATE_FORMAT(updated_at,'%Y-%m-%d %H:%i:%s')
		FROM alert_settings WHERE id=1`).
		Scan(&a.Enabled, &a.BotToken, &a.ChatID, &a.MinLevel, &a.Types, &a.UpdatedAt)
	if err == sql.ErrNoRows {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	if a.MinLevel == "" {
		a.MinLevel = "info"
	}
	return a, nil
}

// SaveAlertSettings 保存通知配置 (bot_token 为空表示保留原值)。
func (s *Store) SaveAlertSettings(ctx context.Context, a *AlertSettings) error {
	if strings.TrimSpace(a.BotToken) == "" {
		_, err := s.db.ExecContext(ctx, `
			UPDATE alert_settings SET enabled=?,chat_id=?,min_level=?,types=? WHERE id=1`,
			a.Enabled, a.ChatID, a.MinLevel, a.Types)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE alert_settings SET enabled=?,bot_token=?,chat_id=?,min_level=?,types=? WHERE id=1`,
		a.Enabled, a.BotToken, a.ChatID, a.MinLevel, a.Types)
	return err
}

// InsertAlertLog 写入通知日志, 返回自增 ID。
func (s *Store) InsertAlertLog(ctx context.Context, l *AlertLog) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO alert_logs (level,type,title,detail,app_id,node_id,tg_status)
		VALUES (?,?,?,?,?,?,?)`,
		l.Level, l.Type, l.Title, l.Detail, l.AppID, l.NodeID, l.TGStatus)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateAlertStatus 更新通知投递状态。
func (s *Store) UpdateAlertStatus(ctx context.Context, id int64, status, errMsg string) error {
	if len(errMsg) > 250 {
		errMsg = errMsg[:250]
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE alert_logs SET tg_status=?, tg_error=? WHERE id=?`, status, errMsg, id)
	return err
}

// ListAlertLogs 查询通知日志 (按类型/级别过滤, 时间倒序)。
func (s *Store) ListAlertLogs(ctx context.Context, typ, level string, limit int) ([]AlertLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	q := `SELECT id,DATE_FORMAT(ts,'%Y-%m-%d %H:%i:%s'),level,type,title,IFNULL(detail,''),
		app_id,node_id,tg_status,tg_error FROM alert_logs WHERE 1=1`
	args := []any{}
	if typ != "" {
		q += ` AND type=?`
		args = append(args, typ)
	}
	if level != "" {
		q += ` AND level=?`
		args = append(args, level)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AlertLog
	for rows.Next() {
		var l AlertLog
		if err := rows.Scan(&l.ID, &l.TS, &l.Level, &l.Type, &l.Title, &l.Detail,
			&l.AppID, &l.NodeID, &l.TGStatus, &l.TGError); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
