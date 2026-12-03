// Package db — 组 & 域名 DAO
// Domain 相关的通用查询、批量搜索、组合筛选、检测目标拉取、老数据迁移都集中在此；
// Group 侧的 Telegram Bot 配置读取与 Token 脱敏也在此统一处理。
package db

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"enterprise-admin/models"

	"github.com/jinzhu/gorm"
)

// ===== Group =====

type GroupDAO struct{}

var GroupDAOInst = GroupDAO{}

// GroupSortColumns 组管理表头可排序列白名单
var GroupSortColumns = SortColumns{
	"id": "id", "name": "name", "sort_order": "sort_order",
	"status": "status", "tg_chat_id": "tg_chat_id", "created_at": "created_at",
}

// MaskTGToken Bot Token 脱敏：只保留前 6 位与后 4 位，明文永不下发前端
func MaskTGToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) <= 12 {
		return "******"
	}
	return s[:6] + "****" + s[len(s)-4:]
}

// attachTGMasks 填充列表中的脱敏 Token；明文 TGToken 因 json:"-" 不会出现在接口响应里
func attachTGMasks(list []models.Group) {
	for i := range list {
		list[i].TGTokenMask = MaskTGToken(list[i].TGToken)
	}
}

// Paginate 组分页查询（末尾统一做 Token 脱敏）
func (GroupDAO) Paginate(q PageQuery) (*PageResult, error) {
	q.ApplySort(GroupSortColumns, "id desc")
	var list []models.Group
	scopes := []func(*gorm.DB) *gorm.DB{}
	if q.Keyword != "" {
		kw := q.Keyword
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB {
			return d.Where("name LIKE ?", "%"+kw+"%")
		})
	}
	q.Normalize()
	q2 := DB().Model(&models.Group{})
	for _, s := range scopes {
		q2 = s(q2)
	}
	var total int
	q2.Count(&total)

	d := DB().Model(&models.Group{})
	for _, s := range scopes {
		d = s(d)
	}
	if err := d.Order(q.Order).Offset(q.Offset()).Limit(q.PageSize).Find(&list).Error; err != nil {
		return nil, err
	}
	attachTGMasks(list)
	return &PageResult{List: list, Total: total, Page: q.Page, PageSize: q.PageSize}, nil
}

// PaginateWithDomains 组分页(预加载域名)
func (GroupDAO) PaginateWithDomains(q PageQuery) (*PageResult, error) {
	q.ApplySort(GroupSortColumns, "id desc")
	var list []models.Group
	scopes := []func(*gorm.DB) *gorm.DB{}
	if q.Keyword != "" {
		kw := q.Keyword
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB {
			return d.Where("name LIKE ?", "%"+kw+"%")
		})
	}
	q.Normalize()
	q2 := DB().Model(&models.Group{})
	for _, s := range scopes {
		q2 = s(q2)
	}
	var total int
	q2.Count(&total)

	d := DB().Model(&models.Group{})
	for _, s := range scopes {
		d = s(d)
	}
	d.Preload("Domains").Order(q.Order).
		Offset(q.Offset()).Limit(q.PageSize).Find(&list)

	attachTGMasks(list)
	return &PageResult{List: list, Total: total, Page: q.Page, PageSize: q.PageSize}, nil
}

// All 获取所有启用组（下拉用）
func (GroupDAO) All() ([]models.Group, error) {
	var list []models.Group
	err := DB().Where("status = ?", 1).Order("sort_order ASC, id DESC").Find(&list).Error
	attachTGMasks(list)
	return list, err
}

// AllForExport 导出全部组（不受分页上限钳制，含域名数统计）
func (GroupDAO) AllForExport(keyword string) ([]models.Group, error) {
	var list []models.Group
	q := DB().Model(&models.Group{})
	if kw := strings.TrimSpace(keyword); kw != "" {
		q = q.Where("name LIKE ?", "%"+kw+"%")
	}
	if err := q.Preload("Domains").Order("id DESC").Limit(50000).Find(&list).Error; err != nil {
		return nil, err
	}
	attachTGMasks(list)
	return list, nil
}

// HasDomains 检查组下是否有域名
func (GroupDAO) HasDomains(groupID int) bool {
	var c int
	DB().Model(&models.Domain{}).Where("group_id = ?", groupID).Count(&c)
	return c > 0
}

// FindTGConfig 读取单个组的完整配置（含明文 Bot Token），仅服务端内部使用
func (GroupDAO) FindTGConfig(id int) (*models.Group, error) {
	var g models.Group
	if err := DB().First(&g, id).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

// TGConfigsByIDs 批量读取组配置，供异常告警按组聚合时一次查询，避免 N+1
func (GroupDAO) TGConfigsByIDs(ids []int) (map[int]models.Group, error) {
	out := make(map[int]models.Group)
	if len(ids) == 0 {
		return out, nil
	}
	var list []models.Group
	if err := DB().Where("id IN (?)", ids).Find(&list).Error; err != nil {
		return nil, err
	}
	for _, g := range list {
		out[g.ID] = g
	}
	return out, nil
}

// ===== Domain =====

type DomainDAO struct{}

var DomainDAOInst = DomainDAO{}

// DomainSortColumns 域名管理表头可排序列白名单
var DomainSortColumns = SortColumns{
	"id": "id", "domain": "domain", "path": "path", "group_id": "group_id", "protocol": "protocol",
	"port": "port", "check_status": "check_status", "http_status_code": "http_status_code",
	"ssl_days_left": "ssl_days_left", "whois_days_left": "whois_days_left",
	"icp_filed": "icp_filed", "google_safe": "google_safe", "created_at": "created_at",
}

// DomainFilter 域名管理组合筛选条件（全部来自下拉框）
//
// 值域约定（与 templates/domains.html 中 select 的 option value 一一对应）：
//   - 各 xxx_enabled / check_status / icp_filed / google_safe：
//     "" 全部，"1" 启用/正常/已备案/安全，"0" 关闭/异常/未备案/爆红，"-1" 未检测
//   - SSLRange / WhoisRange 使用「提前定义」的预置范围枚举，见 daysRangeScope 注释：
//     "" 全部 / unknown 未检测 / expired 已过期 / le7 1~7天 / d30 8~30天 / gt30 30天以上
//   - Protocol："" 全部 / tcp / http / https
//
// 所有值都在 domainScopes 里做白名单校验，非法值直接忽略，不会拼进 SQL。
type DomainFilter struct {
	Keyword string
	GroupID int
	Targets []string // 批量搜索命中的目标列表，空=不限制

	CheckEnabled  string
	SSLEnabled    string
	WhoisEnabled  string
	ICPEnabled    string
	GoogleEnabled string

	CheckStatus  string // 状态检测结果
	SSLRange     string // 证书倒计时范围（预定义）
	WhoisRange   string // 域名到期天数范围（预定义）
	ICPResult    string // ICP 备案结果
	GoogleResult string // GOOGLE 爆红结果
	Protocol     string // 状态检测类型
}

// domainCondition 一条参数化筛选条件（SQL 片段 + 参数），与 GORM 解耦、便于单测
type domainCondition struct {
	sql  string
	args []interface{}
}

// domainConditions 把「下拉框值」按白名单翻译成参数化条件；非法值直接丢弃
func domainConditions(f DomainFilter) []domainCondition {
	conds := []domainCondition{}
	add := func(sql string, args ...interface{}) {
		conds = append(conds, domainCondition{sql: sql, args: args})
	}

	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		// 关键字同时匹配域名与探测路径，方便按 /api/health 这类子路径筛选
		add("(domain LIKE ? OR path LIKE ?)", "%"+kw+"%", "%"+kw+"%")
	}
	if f.GroupID > 0 {
		add("group_id = ?", f.GroupID)
	}
	if len(f.Targets) > 0 {
		add("domain IN (?)", f.Targets)
	}

	// 开关型：只接受 0 / 1
	onOff := func(col, v string) {
		if v == "0" || v == "1" {
			n, _ := strconv.Atoi(v)
			add(col+" = ?", n)
		}
	}
	onOff("check_enabled", f.CheckEnabled)
	onOff("ssl_enabled", f.SSLEnabled)
	onOff("whois_enabled", f.WhoisEnabled)
	onOff("icp_enabled", f.ICPEnabled)
	onOff("google_enabled", f.GoogleEnabled)

	// 三态结果型：1 正常/是，0 异常/否，-1 未检测
	tri := func(col, v string) {
		switch v {
		case "0", "1", "-1":
			n, _ := strconv.Atoi(v)
			add(col+" = ?", n)
		}
	}
	tri("check_status", f.CheckStatus)
	tri("icp_filed", f.ICPResult)
	tri("google_safe", f.GoogleResult)

	// 预定义天数范围（不重叠）：
	//   unknown 未检测        → col = -1
	//   expired 已过期        → col < -1（负数天数）或 col = 0（当天到期）
	//   le7     1~7 天 临期   → col BETWEEN 1 AND 7
	//   d30     8~30 天       → col BETWEEN 8 AND 30
	//   gt30    30 天以上     → col > 30
	daysRange := func(col, v string) {
		switch v {
		case "unknown":
			add(col+" = ?", -1)
		case "expired":
			add("("+col+" < ? OR "+col+" = ?)", -1, 0)
		case "le7":
			add(col+" BETWEEN ? AND ?", 1, 7)
		case "d30":
			add(col+" BETWEEN ? AND ?", 8, 30)
		case "gt30":
			add(col+" > ?", 30)
		}
	}
	daysRange("ssl_days_left", f.SSLRange)
	daysRange("whois_days_left", f.WhoisRange)

	switch f.Protocol {
	case "tcp", "http", "https":
		add("protocol = ?", f.Protocol)
	}
	return conds
}

// domainScopes 把条件转成 GORM scope，供分页与导出复用
func domainScopes(f DomainFilter) []func(*gorm.DB) *gorm.DB {
	scopes := []func(*gorm.DB) *gorm.DB{}
	for _, c := range domainConditions(f) {
		sql, args := c.sql, c.args
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB { return d.Where(sql, args...) })
	}
	return scopes
}

// Paginate 域名分页查询（组合筛选）
func (DomainDAO) Paginate(q PageQuery, f DomainFilter) (*PageResult, error) {
	q.ApplySort(DomainSortColumns, "id desc")
	var list []models.Domain
	scopes := domainScopes(f)

	q.Normalize()
	q2 := DB().Model(&models.Domain{})
	for _, s := range scopes {
		q2 = s(q2)
	}
	var total int
	q2.Count(&total)

	d := DB().Model(&models.Domain{})
	for _, s := range scopes {
		d = s(d)
	}
	if err := d.Order(q.Order).Offset(q.Offset()).Limit(q.PageSize).Find(&list).Error; err != nil {
		return nil, err
	}
	// 批量附加分组信息（一次 IN 查询，避免依赖 GORM 关联预加载）
	attachGroups(list)

	return &PageResult{List: list, Total: total, Page: q.Page, PageSize: q.PageSize}, nil
}

// FindByID
func (DomainDAO) FindByID(id int) (*models.Domain, error) {
	var d models.Domain
	err := DB().First(&d, id).Error
	return &d, err
}

// AllForExport 按当前组合筛选条件导出（上限 5 万条，防止大表拖垮内存）
func (DomainDAO) AllForExport(f DomainFilter) ([]models.Domain, error) {
	var list []models.Domain
	q := DB().Model(&models.Domain{})
	for _, s := range domainScopes(f) {
		q = s(q)
	}
	if err := q.Order("id DESC").Limit(50000).Find(&list).Error; err != nil {
		return nil, err
	}
	attachGroups(list)
	return list, nil
}

// attachGroups 批量填充 Domain.Group（一次 IN 查询，替代 Preload，兼容 gorm v1 各种关联写法）
func attachGroups(list []models.Domain) {
	if len(list) == 0 {
		return
	}
	ids := make([]int, 0, len(list))
	seen := make(map[int]bool)
	for _, d := range list {
		if d.GroupID > 0 && !seen[d.GroupID] {
			seen[d.GroupID] = true
			ids = append(ids, d.GroupID)
		}
	}
	if len(ids) == 0 {
		return
	}
	var gs []models.Group
	if err := DB().Where("id IN (?)", ids).Find(&gs).Error; err != nil {
		return
	}
	m := make(map[int]models.Group, len(gs))
	for _, g := range gs {
		m[g.ID] = g
	}
	for i := range list {
		if g, ok := m[list[i].GroupID]; ok {
			gg := g
			list[i].Group = &gg
		}
	}
}

// BatchSearch 批量搜索域名/IP
//   - fuzzy=false 精确匹配, fuzzy=true 模糊匹配
//   - 返回命中记录、未命中的关键词
func (DomainDAO) BatchSearch(keywords []string, fuzzy bool) ([]models.Domain, []string, error) {
	clean := dedupKeywords(keywords)
	if len(clean) == 0 {
		return nil, nil, fmt.Errorf("关键词不能为空")
	}

	var list []models.Domain
	q := DB().Model(&models.Domain{})
	if fuzzy {
		parts := make([]string, 0, len(clean))
		args := make([]interface{}, 0, len(clean))
		for _, k := range clean {
			parts = append(parts, "domain LIKE ?")
			args = append(args, "%"+k+"%")
		}
		q = q.Where(strings.Join(parts, " OR "), args...)
	} else {
		q = q.Where("domain IN (?)", clean)
	}
	if err := q.Order("id DESC").Limit(500).Find(&list).Error; err != nil {
		return nil, nil, err
	}
	attachGroups(list)

	hit := make(map[string]bool, len(list))
	for _, d := range list {
		hit[strings.ToLower(d.Domain)] = true
	}
	var missing []string
	for _, k := range clean {
		found := hit[strings.ToLower(k)]
		if !found && fuzzy {
			for h := range hit {
				if strings.Contains(h, strings.ToLower(k)) {
					found = true
					break
				}
			}
		}
		if !found {
			missing = append(missing, k)
		}
	}
	return list, missing, nil
}

// ExistsName 判断检测目标是否已存在（忽略大小写与首尾空格）。
// excludeID > 0 时排除自身，供编辑时校验唯一性。
func (DomainDAO) ExistsName(name string, excludeID int) (bool, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return false, nil
	}
	q := DB().Model(&models.Domain{}).Where("LOWER(domain) = ?", name)
	if excludeID > 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var c int
	if err := q.Count(&c).Error; err != nil {
		return false, err
	}
	return c > 0, nil
}

// ExistingSet 返回已存在的域名集合（批量添加去重用）
func (DomainDAO) ExistingSet(names []string) (map[string]bool, error) {
	result := make(map[string]bool)
	if len(names) == 0 {
		return result, nil
	}
	var list []string
	if err := DB().Model(&models.Domain{}).Where("domain IN (?)", names).Pluck("domain", &list).Error; err != nil {
		return nil, err
	}
	for _, n := range list {
		result[strings.ToLower(n)] = true
	}
	return result, nil
}

// FindTargetRowsForTask 检测任务专用：自动扫描 domains 表，按「任务类型 + 对应检测开关」
// 取出全部已开启的目标完整行。任务不绑定任何目标 ID，新增/修改域名后下一次任务自动生效。
//
// 筛选规则（与 README 保持一致）：
//
//	tcp_check    → check_enabled=1 AND protocol='tcp'
//	http_check   → check_enabled=1 AND protocol IN ('http','https')
//	ssl_check    → ssl_enabled=1
//	whois_check  → whois_enabled=1 AND target_kind='domain'（IP 无 WHOIS）
//	icp_check    → icp_enabled=1
//	google_check → google_enabled=1
//
// 没有记录级 status 条件；返回的 Domain.Group 已由 attachGroups 批量填充，供写入 check_results。
func (DomainDAO) FindTargetRowsForTask(taskType string) ([]models.Domain, error) {
	q := DB().Model(&models.Domain{})
	switch taskType {
	case "tcp_check":
		q = q.Where("check_enabled = ? AND protocol = ?", 1, "tcp")
	case "http_check":
		q = q.Where("check_enabled = ? AND protocol IN (?)", 1, []string{"http", "https"})
	case "ssl_check":
		q = q.Where("ssl_enabled = ?", 1)
	case "whois_check":
		q = q.Where("whois_enabled = ? AND target_kind = ?", 1, "domain")
	case "icp_check":
		q = q.Where("icp_enabled = ?", 1)
	case "google_check":
		q = q.Where("google_enabled = ?", 1)
	default:
		return nil, fmt.Errorf("不支持的任务类型: %s", taskType)
	}

	var list []models.Domain
	if err := q.Order("id ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	attachGroups(list)
	return list, nil
}

// FindTargetsForTask 只返回目标名称（写任务日志文件用）
func (DomainDAO) FindTargetsForTask(taskType string) ([]string, error) {
	list, err := DomainDAOInst.FindTargetRowsForTask(taskType)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(list))
	for _, d := range list {
		names = append(names, d.Domain)
	}
	return names, nil
}

// UpdateCheckFields 把一次检测的最新值回写 domains 表（只更新传入字段，不碰开关）
func (DomainDAO) UpdateCheckFields(id int, fields map[string]interface{}) error {
	if id <= 0 || len(fields) == 0 {
		return nil
	}
	return DB().Model(&models.Domain{}).Where("id = ?", id).Updates(fields).Error
}

// EnsureDomainDefaults 老库升级：AutoMigrate 新增列后，旧记录的开关值默认都是 0，
// 这里一次性补齐默认值并识别 IP 类型。
// 以 target_kind 为空作为「尚未初始化」的哨兵，新建记录已由 controller 填充，故幂等。
func EnsureDomainDefaults() (int, error) {
	var list []models.Domain
	if err := DB().Where("target_kind = '' OR target_kind IS NULL").Find(&list).Error; err != nil {
		return 0, err
	}
	for i := range list {
		d := &list[i]
		kind := "domain"
		if net.ParseIP(strings.TrimSpace(d.Domain)) != nil {
			kind = "ip"
		}
		protocol := strings.ToLower(d.Protocol)
		if protocol != "tcp" && protocol != "http" && protocol != "https" {
			protocol = "http"
		}
		DB().Model(&models.Domain{}).Where("id = ?", d.ID).Updates(map[string]interface{}{
			"target_kind":    kind,
			"protocol":       protocol,
			"check_enabled":  1,
			"ssl_enabled":    1,
			"whois_enabled":  1,
			"icp_enabled":    0,
			"google_enabled": 0,
		})
	}
	return len(list), nil
}

// dedupKeywords 去空白、去重、忽略大小写重复
func dedupKeywords(in []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		key := strings.ToLower(v)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	return out
}
