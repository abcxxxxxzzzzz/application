// Package redis — 通用 KV DAO + 批量操作
// 提供开箱即用的 Redis 增删改查 + 批量操作，方便二开扩展
package redis

import (
	"fmt"
	"time"
)

// ===== 单键操作 =====

// Set 设置 key-value，支持过期时间(秒)，expire<=0 表示永不过期
func Set(key, value string, expireSeconds int) error {
	if expireSeconds > 0 {
		return Client().Set(Ctx(), key, value, time.Duration(expireSeconds)*time.Second).Err()
	}
	return Client().Set(Ctx(), key, value, 0).Err()
}

// Get 获取 key 的值
func Get(key string) (string, error) {
	val, err := Client().Get(Ctx(), key).Result()
	if err != nil {
		return "", err
	}
	return val, nil
}

// Exists 检查 key 是否存在
func Exists(key string) (bool, error) {
	n, err := Client().Exists(Ctx(), key).Result()
	return n > 0, err
}

// Del 删除 key
func Del(key string) error {
	return Client().Del(Ctx(), key).Err()
}

// Expire 设置过期时间
func Expire(key string, expireSeconds int) error {
	return Client().Expire(Ctx(), key, time.Duration(expireSeconds)*time.Second).Err()
}

// TTL 获取剩余过期时间(秒)
func TTL(key string) (int64, error) {
	d, err := Client().TTL(Ctx(), key).Result()
	if err != nil {
		return 0, err
	}
	return int64(d.Seconds()), nil
}

// Type 获取 key 的类型
func Type(key string) (string, error) {
	return Client().Type(Ctx(), key).Result()
}

// Rename 重命名 key
func Rename(oldKey, newKey string) error {
	return Client().Rename(Ctx(), oldKey, newKey).Err()
}

// ===== 批量操作 =====

// MSet 批量设置 key-value
func MSet(pairs map[string]string) error {
	if len(pairs) == 0 {
		return fmt.Errorf("pairs 不能为空")
	}
	args := make([]interface{}, 0, len(pairs)*2)
	for k, v := range pairs {
		args = append(args, k, v)
	}
	return Client().MSet(Ctx(), args...).Err()
}

// MGet 批量获取
func MGet(keys []string) (map[string]string, error) {
	if len(keys) == 0 {
		return nil, fmt.Errorf("keys 不能为空")
	}
	result, err := Client().MGet(Ctx(), keys...).Result()
	if err != nil {
		return nil, err
	}
	m := make(map[string]string)
	for i, v := range result {
		if v != nil {
			m[keys[i]] = fmt.Sprintf("%v", v)
		} else {
			m[keys[i]] = ""
		}
	}
	return m, nil
}

// DelMany 批量删除
func DelMany(keys []string) (int64, error) {
	if len(keys) == 0 {
		return 0, fmt.Errorf("keys 不能为空")
	}
	n, err := Client().Del(Ctx(), keys...).Result()
	return n, err
}

// UpdateMany 批量更新（重新 MSet）
func UpdateMany(pairs map[string]string) error {
	return MSet(pairs)
}

// ===== 列表操作（二开扩展参考） =====

// LPush 向列表头部插入
func LPush(key string, values ...interface{}) error {
	return Client().LPush(Ctx(), key, values...).Err()
}

// RPush 向列表尾部插入
func RPush(key string, values ...interface{}) error {
	return Client().RPush(Ctx(), key, values...).Err()
}

// LRange 获取列表范围
func LRange(key string, start, stop int64) ([]string, error) {
	return Client().LRange(Ctx(), key, start, stop).Result()
}

// LLen 列表长度
func LLen(key string) (int64, error) {
	return Client().LLen(Ctx(), key).Result()
}

// ===== Hash 操作 =====

// HSet 设置 Hash 字段
func HSet(key, field, value string) error {
	return Client().HSet(Ctx(), key, field, value).Err()
}

// HGet 获取 Hash 字段
func HGet(key, field string) (string, error) {
	return Client().HGet(Ctx(), key, field).Result()
}

// HGetAll 获取全部字段
func HGetAll(key string) (map[string]string, error) {
	return Client().HGetAll(Ctx(), key).Result()
}

// HDel 删除 Hash 字段
func HDel(key string, fields ...string) error {
	return Client().HDel(Ctx(), key, fields...).Err()
}

// ===== 管理操作 =====

// ScanAll 扫描所有 key（分页式）
// cursor 从 0 开始，返回新的 cursor 和匹配的 keys
func ScanAll(cursor uint64, pattern string, count int64) (uint64, []string, error) {
	keys, newCursor, err := Client().Scan(Ctx(), cursor, pattern, count).Result()
	if err != nil {
		return 0, nil, err
	}
	return newCursor, keys, nil
}

// ScanKeys 按模式获取所有 key（自动翻页）
func ScanKeys(pattern string) ([]string, error) {
	var allKeys []string
	var cursor uint64 = 0
	for {
		keys, newCursor, err := Client().Scan(Ctx(), cursor, pattern, 100).Result()
		if err != nil {
			return nil, err
		}
		allKeys = append(allKeys, keys...)
		cursor = newCursor
		if cursor == 0 {
			break
		}
	}
	return allKeys, nil
}

// Info 获取 Redis 信息
func Info() (string, error) {
	return Client().Info(Ctx()).Result()
}

// DBSize 获取 key 总数
func DBSize() (int64, error) {
	return Client().DBSize(Ctx()).Result()
}

// FlushDB 清空当前库（危险操作）
func FlushDB() error {
	return Client().FlushDB(Ctx()).Err()
}
