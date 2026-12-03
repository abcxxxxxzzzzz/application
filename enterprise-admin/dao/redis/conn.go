// Package redis — Redis 连接管理
package redis

import (
	"context"
	"fmt"
	"log"

	"github.com/redis/go-redis/v9"
)

var (
	client *redis.Client
	ctx    = context.Background()
)

// Init 初始化 Redis 连接
func Init(addr, password string, db int) error {
	client = redis.NewClient(&redis.Options{
		Addr:         addr,
		Password:     password,
		DB:           db,
		PoolSize:     20,
		MinIdleConns: 5,
	})

	if err := client.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("redis ping: %w", err)
	}

	log.Println("[Redis] connected")
	return nil
}

// Client 返回全局 *redis.Client
func Client() *redis.Client { return client }

// Ctx 返回默认 context
func Ctx() context.Context { return ctx }

// Close 关闭连接
func Close() error {
	if client != nil {
		return client.Close()
	}
	return nil
}
