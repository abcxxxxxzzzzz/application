// Package db — 小工具
package db

import "time"

// gormNowExpr 返回当前时间指针（用于 gorm Update 的值）
func gormNowExpr() *time.Time {
	t := time.Now()
	return &t
}
