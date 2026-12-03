// Package db — 通用泛型 DAO
// 提供开箱即用的 CRUD + 批量操作 + 导出，业务 DAO 继承后只需补充自定义查询
package db

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/jinzhu/gorm"
)

// ===== 通用分页参数 =====

type PageQuery struct {
	Page     int    `json:"page"`
	PageSize int    `json:"page_size"`
	Keyword  string `json:"keyword"`
	Order    string `json:"-"` // 最终安全的 ORDER BY 片段，由 ApplySort 生成，不接受前端直接传入
	SortBy   string `json:"sort_by"`
	SortDir  string `json:"sort_dir"`
}

// MaxPageSize 分页每页条数上限（前端下拉框提供 10/20/50/100/200）
const MaxPageSize = 200

func (q *PageQuery) Normalize() {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PageSize < 1 {
		q.PageSize = 10
	}
	if q.PageSize > MaxPageSize {
		q.PageSize = MaxPageSize
	}
	if q.Order == "" {
		q.Order = "id desc"
	}
}

func (q *PageQuery) Offset() int { return (q.Page - 1) * q.PageSize }

// SortColumns 表头排序白名单：前端 sort_by → 真实 SQL 列名。
// 非法列名一律回退到默认排序，绝不把用户输入直接拼进 ORDER BY。
type SortColumns map[string]string

// SafeOrder 把 sort_by / sort_dir 翻译成安全的 ORDER BY 片段。
//   - allowed: 该表允许排序的列白名单
//   - def: 未指定或非法时的默认排序（如 "id desc"）
//
// 除主键外统一追加 ", id DESC" 作为稳定次序，避免相同值分页时顺序抖动。
func SafeOrder(sortBy, sortDir, def string, allowed SortColumns) string {
	col, ok := allowed[strings.ToLower(strings.TrimSpace(sortBy))]
	if !ok || col == "" {
		return def
	}
	dir := strings.ToLower(strings.TrimSpace(sortDir))
	if dir != "asc" && dir != "desc" {
		dir = "asc"
	}
	if col == "id" {
		return "id " + dir
	}
	return col + " " + dir + ", id DESC"
}

// ApplySort 在 DAO 的 Paginate 入口调用，把前端排序参数落到 q.Order
func (q *PageQuery) ApplySort(allowed SortColumns, def string) {
	q.Order = SafeOrder(q.SortBy, q.SortDir, def, allowed)
}

// PageResult 分页返回
type PageResult struct {
	List     interface{} `json:"list"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
}

// ===== 通用 CRUD =====

// Create 插入单条
func Create(model interface{}) error {
	return DB().Create(model).Error
}

// FindByID 按主键查询
func FindByID(model interface{}, id int) error {
	return DB().First(model, id).Error
}

// Update 更新（使用 map 指定字段）
func Update(model interface{}, id int, fields map[string]interface{}) error {
	return DB().Model(model).Where("id = ?", id).Updates(fields).Error
}

// Delete 软删除或硬删除（取决于模型是否有 DeletedAt 字段）
func Delete(model interface{}, id int) error {
	return DB().Where("id = ?", id).Delete(model).Error
}

// Count 统计
func Count(model interface{}) (int, error) {
	var c int
	err := DB().Model(model).Count(&c).Error
	return c, err
}

// ===== 通用分页查询 =====

// Paginate 通用分页查询
//   - dest: &[]Model 切片指针
//   - model: Model{} 实例（用于 Count）
//   - query: 分页参数
//   - scopes: 额外的 gorm Scope 函数（如 Where、Preload）
func Paginate(dest, model interface{}, query PageQuery, scopes ...func(*gorm.DB) *gorm.DB) (*PageResult, error) {
	query.Normalize()

	q := DB().Model(model)
	for _, s := range scopes {
		q = s(q)
	}

	var total int
	if err := q.Count(&total).Error; err != nil {
		return nil, err
	}

	data := DB().Model(model)
	for _, s := range scopes {
		data = s(data)
	}
	if err := data.Order(query.Order).
		Offset(query.Offset()).Limit(query.PageSize).
		Find(dest).Error; err != nil {
		return nil, err
	}

	return &PageResult{
		List:     dest,
		Total:    total,
		Page:     query.Page,
		PageSize: query.PageSize,
	}, nil
}

// ===== 批量操作 =====

// BatchCreate 批量创建
// jinzhu/gorm v1 不支持 slice 一次性插入，这里逐条 Create，保证兼容全部模型
func BatchCreate(items interface{}) error {
	rv := reflect.ValueOf(items)
	if rv.Kind() == reflect.Ptr {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Slice {
		return DB().Create(items).Error
	}
	for i := 0; i < rv.Len(); i++ {
		item := rv.Index(i).Addr().Interface()
		if err := DB().Create(item).Error; err != nil {
			return err
		}
	}
	return nil
}

// BatchUpdate 批量更新指定字段（按 ID）
//   - model: Model{} 实例
//   - ids: 要更新的记录 ID 列表
//   - fields: 要更新的字段 map
func BatchUpdate(model interface{}, ids []int, fields map[string]interface{}) error {
	if len(ids) == 0 {
		return fmt.Errorf("ids 不能为空")
	}
	return DB().Model(model).Where("id IN (?)", ids).Updates(fields).Error
}

// BatchDelete 批量删除
func BatchDelete(model interface{}, ids []int) error {
	if len(ids) == 0 {
		return fmt.Errorf("ids 不能为空")
	}
	return DB().Where("id IN (?)", ids).Delete(model).Error
}

// ===== 导出 =====

// ExportCSV 导出为 CSV 文件
//   - rows: []map[string]interface{} 或结构体切片
//   - headers: 列名 → CSV 表头
//   - fields: 字段名 → 对应数据 key
func ExportCSV(rows interface{}, headers, fields []string) (string, error) {
	tmpFile := fmt.Sprintf("/tmp/export_%d.csv", time.Now().UnixNano())
	f, err := os.Create(tmpFile)
	if err != nil {
		// Windows fallback
		tmpFile = fmt.Sprintf("export_%d.csv", time.Now().UnixNano())
		f, err = os.Create(tmpFile)
		if err != nil {
			return "", err
		}
	}
	defer f.Close()

	// 写 UTF-8 BOM（方便 Excel 打开）
	f.Write([]byte{0xEF, 0xBB, 0xBF})

	w := csv.NewWriter(f)
	w.Write(headers)

	rv := reflect.ValueOf(rows)
	if rv.Kind() == reflect.Ptr {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Slice {
		return "", fmt.Errorf("rows must be a slice")
	}

	for i := 0; i < rv.Len(); i++ {
		item := rv.Index(i)
		var record []string
		for _, fieldName := range fields {
			val := ""
			if item.Kind() == reflect.Map {
				kv := item.MapIndex(reflect.ValueOf(fieldName))
				if kv.IsValid() {
					val = fmt.Sprintf("%v", kv.Interface())
				}
			} else {
				// 结构体：尝试字段名和 JSON tag
				fv := getFieldByTag(item, fieldName)
				if fv.IsValid() {
					val = fmt.Sprintf("%v", fv.Interface())
				}
			}
			record = append(record, val)
		}
		w.Write(record)
	}
	w.Flush()
	return tmpFile, nil
}

// ExportJSON 导出为 JSON 文件
func ExportJSON(rows interface{}) (string, error) {
	tmpFile := fmt.Sprintf("export_%d.json", time.Now().UnixNano())
	f, err := os.Create(tmpFile)
	if err != nil {
		return "", err
	}
	defer f.Close()

	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rows); err != nil {
		return "", err
	}
	return tmpFile, nil
}

// ===== helpers =====

func getFieldByTag(v reflect.Value, tag string) reflect.Value {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		jsonTag := field.Tag.Get("json")
		name := strings.Split(jsonTag, ",")[0]
		if name == tag || field.Name == tag {
			return v.Field(i)
		}
	}
	return reflect.Value{}
}

// IDsFromRequest 把 ["1","2","3"] → []int
func IDsFromRequest(ids []string) []int {
	var result []int
	for _, s := range ids {
		if n, err := strconv.Atoi(s); err == nil {
			result = append(result, n)
		}
	}
	return result
}
