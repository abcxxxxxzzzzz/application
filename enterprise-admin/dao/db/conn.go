// Package db — MySQL 连接管理 + GORM 实例
// 全局通过 db.DB() 获取 *gorm.DB 句柄
package db

import (
	"fmt"
	"log"
	"time"

	"github.com/jinzhu/gorm"
	_ "github.com/jinzhu/gorm/dialects/mysql"
)

var (
	gormDB  *gorm.DB
	maxIdle = 10
	maxOpen = 100
)

// Init 初始化 MySQL 连接，并自动建表
func Init(dsn string) error {
	conn, err := gorm.Open("mysql", dsn)
	if err != nil {
		return fmt.Errorf("mysql connect: %w", err)
	}
	conn.DB().SetMaxIdleConns(maxIdle)
	conn.DB().SetMaxOpenConns(maxOpen)
	conn.DB().SetConnMaxLifetime(time.Hour)
	gormDB = conn

	log.Println("[DB] MySQL connected")
	return nil
}

// DB 返回全局 *gorm.DB
func DB() *gorm.DB { return gormDB }

// Close 关闭连接
func Close() {
	if gormDB != nil {
		gormDB.Close()
	}
}
