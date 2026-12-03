// Package controllers — 域名管理
// 检测目标可为域名或 IP；每个检测项都有独立开关（定时任务按开关筛选目标）；
// 无记录级启用状态、无最后检查时间字段；历史检测结果存 check_results 表
// 提供 CRUD / 批量添加 / 批量搜索 / 批量改分组 / 批量改检测开关 / 导出
package controllers

import (
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"enterprise-admin/dao/db"
	"enterprise-admin/models"
	"enterprise-admin/utils"

	"github.com/gin-gonic/gin"
)

// DomainController
type DomainController struct{}

// domainInput 新建/编辑入参
// 开关字段用 *int 以便区分「未传(用默认值)」与「显式传 0(关闭)」
type domainInput struct {
	GroupID       int     `json:"group_id"`
	Domain        string  `json:"domain"`   // 可传纯 host，也可传带协议/端口/路径的完整 URL
	Path          string  `json:"path"`     // 探测路径，默认 "/"；若 Domain 里带了路径则以 Domain 为准
	Protocol      string  `json:"protocol"` // tcp / http / https
	Port          int     `json:"port"`
	CheckEnabled  *int    `json:"check_enabled"`
	SSLEnabled    *int    `json:"ssl_enabled"`
	WhoisEnabled  *int    `json:"whois_enabled"`
	ICPEnabled    *int    `json:"icp_enabled"`
	GoogleEnabled *int    `json:"google_enabled"`
	Remark        *string `json:"remark"`
}

// 批量更新允许修改的字段白名单（结果字段由定时任务维护，禁止前端直接改）
// 注意：domain 不在白名单内 —— 检测目标全局唯一，批量改会造成大量冲突，
// 需要改名请用单条编辑（会做唯一性校验）。
var domainBatchFields = map[string]bool{
	"group_id": true, "target_kind": true,
	"path": true, "protocol": true, "port": true, "remark": true,
	"check_enabled": true, "ssl_enabled": true, "whois_enabled": true,
	"icp_enabled": true, "google_enabled": true,
}

func intOr(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

func validProtocol(p string) bool {
	return p == "tcp" || p == "http" || p == "https"
}

// normalizeDomainName 统一清洗 host：去掉首尾空白（含全角空格）并转小写。
// 域名 / IP 大小写不敏感，统一小写后即可用唯一索引与大小写无关地判重。
// 注意：只处理 host，路径由 normalizePath 单独处理（路径大小写敏感）。
func normalizeDomainName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\u3000") // 全角空格
	return strings.ToLower(s)
}

// normalizePath 规整探测路径：空 → "/"，保证以 "/" 开头，去掉 ?query / #frag，限长 255。
func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	// 折叠重复斜杠（但保留开头的单个 /）
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	if len(p) > 255 {
		p = p[:255]
	}
	return p
}

// targetParts 解析后的目标组成
type targetParts struct {
	Host    string // 已小写，不含方括号
	Port    int    // 0 表示输入里没写端口
	Path    string // 永远以 "/" 开头
	HasPath bool   // 输入里是否显式带了路径（用于区分「没写」与「写了 /」）
	Scheme  string // http / https；空表示输入里没写协议
}

// parseTarget 解析用户输入的目标，兼容这些写法：
//
//	example.com
//	example.com/api/health
//	1.2.3.4:8080
//	https://example.com:8443/api/health?x=1#frag
//	[::1]:8080/health
//	::1
//
// 之前的问题：路径被直接丢弃，导致「带路径的目标」永远只探测根路径。
// 现在把 host / port / path / scheme 全部拆出来，分别入库。
func parseTarget(raw string) targetParts {
	p := targetParts{Path: "/"}
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "\u3000")
	if s == "" {
		return p
	}

	// 1) 显式协议
	switch {
	case strings.HasPrefix(strings.ToLower(s), "https://"):
		p.Scheme, s = "https", s[len("https://"):]
	case strings.HasPrefix(strings.ToLower(s), "http://"):
		p.Scheme, s = "http", s[len("http://"):]
	}

	// 2) 去掉 user:pass@（仅当 @ 出现在路径之前）
	if at := strings.LastIndex(s, "@"); at >= 0 {
		if slash := strings.IndexAny(s, "/?#"); slash < 0 || at < slash {
			s = s[at+1:]
		}
	}

	// 3) 分离路径 / 查询串 / 锚点
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		rest := s[i:]
		s = s[:i]
		if j := strings.IndexAny(rest, "?#"); j >= 0 {
			rest = rest[:j]
		}
		p.Path = normalizePath(rest)
		p.HasPath = true
	}

	// 4) host:port
	host, port := s, 0
	if h, ps, err := net.SplitHostPort(s); err == nil {
		host = h
		if n, e := strconv.Atoi(ps); e == nil && n > 0 && n <= 65535 {
			port = n
		}
	} else if strings.Count(s, ":") == 1 {
		// 兜底：example.com:8080（SplitHostPort 理论上已覆盖）
		parts := strings.SplitN(s, ":", 2)
		if n, e := strconv.Atoi(parts[1]); e == nil && n > 0 && n <= 65535 {
			host, port = parts[0], n
		}
	}

	p.Host = normalizeDomainName(strings.Trim(host, "[]"))
	p.Port = port
	return p
}

func defaultPort(p string) int {
	if p == "https" {
		return 443
	}
	return 80
}

// applyDefaults 统一填充默认值（唯一入口，方便二开调整默认策略）
// 默认：状态检测/SSL/WHOIS 启用；ICP/GOOGLE 关闭
func applyDefaults(in *domainInput, d *models.Domain) {
	// 解析用户输入：兼容「纯域名」「域名+路径」「完整 URL」「host:port」
	parts := parseTarget(in.Domain)

	d.GroupID = in.GroupID
	d.Domain = parts.Host

	// 路径：输入里显式带了路径则以输入为准，否则用表单的「路径」字段
	if parts.HasPath {
		d.Path = parts.Path
	} else {
		d.Path = normalizePath(in.Path)
	}

	// 自动识别 IP / 域名（仅用于业务筛选，如 WHOIS 跳过 IP，页面不展示）
	d.TargetKind = "domain"
	if net.ParseIP(d.Domain) != nil {
		d.TargetKind = "ip"
	}

	// 协议优先级：输入里的 scheme > 表单选择（显式选了 tcp 时不覆盖）> http
	d.Protocol = strings.ToLower(strings.TrimSpace(in.Protocol))
	if parts.Scheme != "" && d.Protocol != "tcp" {
		d.Protocol = parts.Scheme
	}
	if !validProtocol(d.Protocol) {
		d.Protocol = "http"
	}

	// 端口优先级：输入里的端口 > 表单端口 > 协议默认端口
	d.Port = parts.Port
	if d.Port <= 0 {
		d.Port = in.Port
	}
	if d.Port <= 0 || d.Port > 65535 {
		d.Port = defaultPort(d.Protocol)
	}

	d.CheckEnabled = intOr(in.CheckEnabled, 1)
	d.SSLEnabled = intOr(in.SSLEnabled, 1)
	d.WhoisEnabled = intOr(in.WhoisEnabled, 1)
	d.ICPEnabled = intOr(in.ICPEnabled, 0)
	d.GoogleEnabled = intOr(in.GoogleEnabled, 0)
	if in.Remark != nil {
		d.Remark = *in.Remark
	}
}

// MigrateDomainPaths 老数据迁移：早期版本会把路径直接写进 domain 字段
// （如 example.com/api/health），导致 HTTP 检测永远只探测根路径。
// 这里把误填的「域名+路径」拆成 domain + path，幂等可重复执行。
//
// 返回 (迁移条数, 冲突跳过条数, error)。冲突指拆分后的域名已存在于另一条记录，
// 受 domain 唯一索引限制无法自动合并，需要人工处理（保留哪一条、路径改成什么）。
func MigrateDomainPaths() (int, int, error) {
	var list []models.Domain
	if err := db.DB().Where("domain LIKE ? OR domain LIKE ?", "%/%", "%://%").
		Find(&list).Error; err != nil {
		return 0, 0, err
	}

	migrated, conflicts := 0, 0
	for i := range list {
		d := &list[i]
		parts := parseTarget(d.Domain)
		if parts.Host == "" || parts.Host == d.Domain {
			continue
		}

		exists, err := db.DomainDAOInst.ExistsName(parts.Host, d.ID)
		if err != nil {
			continue
		}
		if exists {
			conflicts++
			continue
		}

		fields := map[string]interface{}{
			"domain":      parts.Host,
			"target_kind": "domain",
		}
		if net.ParseIP(parts.Host) != nil {
			fields["target_kind"] = "ip"
		}
		if parts.HasPath {
			fields["path"] = parts.Path
		}
		if parts.Port > 0 {
			fields["port"] = parts.Port
		}
		if parts.Scheme != "" && strings.ToLower(strings.TrimSpace(d.Protocol)) != "tcp" {
			fields["protocol"] = parts.Scheme
		}
		if err := db.Update(&models.Domain{}, d.ID, fields); err == nil {
			migrated++
		}
	}
	return migrated, conflicts, nil
}

// Page GET /domains
func (dc *DomainController) Page(c *gin.Context) {
	c.HTML(http.StatusOK, "domains.html", gin.H{"username": getUsername(c)})
}

// domainFilterFromGin 从 query 构造「全部下拉框」组合筛选条件。
// 值域白名单校验在 dao/db/group_domain.go 的 domainScopes 中完成。
func domainFilterFromGin(c *gin.Context) db.DomainFilter {
	return db.DomainFilter{
		Keyword:       c.Query("keyword"),
		GroupID:       utils.QueryInt(c, "group_id", 0),
		Targets:       splitTargets(c.Query("targets")),
		CheckEnabled:  c.Query("check_enabled"),
		SSLEnabled:    c.Query("ssl_enabled"),
		WhoisEnabled:  c.Query("whois_enabled"),
		ICPEnabled:    c.Query("icp_enabled"),
		GoogleEnabled: c.Query("google_enabled"),
		CheckStatus:   c.Query("check_status"),
		SSLRange:      c.Query("ssl_range"),
		WhoisRange:    c.Query("whois_range"),
		ICPResult:     c.Query("icp_result"),
		GoogleResult:  c.Query("google_result"),
		Protocol:      c.Query("protocol"),
	}
}

// List GET /api/domains
// 支持 keyword / group_id / targets(批量搜索) 以及 11 个下拉框组合筛选
func (dc *DomainController) List(c *gin.Context) {
	q := utils.PageQueryFromGin(c)
	result, err := db.DomainDAOInst.Paginate(q, domainFilterFromGin(c))
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, result)
}

func splitTargets(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Create POST /api/domains
func (dc *DomainController) Create(c *gin.Context) {
	var in domainInput
	if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.Domain) == "" || in.GroupID == 0 {
		utils.Fail400(c, "参数错误：检测目标和所属组不能为空")
		return
	}
	var d models.Domain
	applyDefaults(&in, &d)
	// 检测目标全局唯一（忽略大小写）
	if exists, err := db.DomainDAOInst.ExistsName(d.Domain, 0); err != nil {
		utils.Fail500(c, "查询失败")
		return
	} else if exists {
		utils.Fail400(c, "该检测目标已存在："+d.Domain)
		return
	}
	if err := db.Create(&d); err != nil {
		utils.Fail500(c, "创建失败")
		return
	}
	utils.Success(c, d)
}

// BatchCreate POST /api/domains/batch
// 通用批量创建（items 数组），二开可直接复用
func (dc *DomainController) BatchCreate(c *gin.Context) {
	var req struct {
		Items []domainInput `json:"items"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Items) == 0 {
		utils.Fail400(c, "数据不能为空")
		return
	}
	// 先清洗全部目标，再与数据库已有记录比对，保证唯一
	prepared := make([]models.Domain, 0, len(req.Items))
	names := make([]string, 0, len(req.Items))
	for i := range req.Items {
		if strings.TrimSpace(req.Items[i].Domain) == "" || req.Items[i].GroupID == 0 {
			continue
		}
		var d models.Domain
		applyDefaults(&req.Items[i], &d)
		prepared = append(prepared, d)
		names = append(names, d.Domain)
	}
	existing, err := db.DomainDAOInst.ExistingSet(names)
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}

	list := make([]models.Domain, 0, len(prepared))
	seen := make(map[string]bool, len(prepared))
	var skipped []string
	for _, d := range prepared {
		if seen[d.Domain] {
			skipped = append(skipped, d.Domain+" (列表内重复)")
			continue
		}
		seen[d.Domain] = true
		if existing[d.Domain] {
			skipped = append(skipped, d.Domain+" (已存在)")
			continue
		}
		list = append(list, d)
	}
	if len(list) == 0 {
		utils.Success(c, gin.H{"created": 0, "skipped": len(skipped), "items": skipped})
		return
	}
	if err := db.BatchCreate(&list); err != nil {
		utils.Fail500(c, "批量创建失败")
		return
	}
	utils.Success(c, gin.H{"created": len(list), "skipped": len(skipped), "items": skipped})
}

// BatchCreateText POST /api/domains/batch-text
// 批量添加模态框专用：一次性粘贴多行域名/IP，支持「换行 / 逗号 / 空格」分隔、
// 支持 http(s):// 前缀、支持 host:port 单独指定端口
func (dc *DomainController) BatchCreateText(c *gin.Context) {
	var req struct {
		GroupID       int     `json:"group_id"`
		Protocol      string  `json:"protocol"`
		Port          int     `json:"port"`
		CheckEnabled  *int    `json:"check_enabled"`
		SSLEnabled    *int    `json:"ssl_enabled"`
		WhoisEnabled  *int    `json:"whois_enabled"`
		ICPEnabled    *int    `json:"icp_enabled"`
		GoogleEnabled *int    `json:"google_enabled"`
		Remark        *string `json:"remark"`
		Lines         string  `json:"lines"`
		SkipDuplicate bool    `json:"skip_duplicate"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.GroupID == 0 || strings.TrimSpace(req.Lines) == "" {
		utils.Fail400(c, "参数错误：所属组和域名列表不能为空")
		return
	}

	parsed := parseTargetLines(req.Lines)
	if len(parsed) == 0 {
		utils.Fail400(c, "未解析到有效的域名或 IP")
		return
	}

	// 去重（与数据库已有记录比较）
	allNames := make([]string, 0, len(parsed))
	for _, p := range parsed {
		allNames = append(allNames, p.Domain)
	}
	// 检测目标全局唯一：无论是否勾选「跳过」，重复项都不再入库
	existing := make(map[string]bool)
	if set, err := db.DomainDAOInst.ExistingSet(allNames); err == nil {
		existing = set
	}

	list := make([]models.Domain, 0, len(parsed))
	seen := make(map[string]bool)
	var skipped []string
	for _, p := range parsed {
		key := strings.ToLower(p.Domain)
		if seen[key] {
			skipped = append(skipped, p.Domain+" (列表内重复)")
			continue
		}
		seen[key] = true
		if existing[key] {
			skipped = append(skipped, p.Domain+" (已存在)")
			continue
		}

		in := domainInput{
			GroupID:       req.GroupID,
			Domain:        p.Domain, // 纯 host（路径/协议已单独拆出）
			Path:          p.Path,
			Protocol:      req.Protocol,
			Port:          req.Port,
			CheckEnabled:  req.CheckEnabled,
			SSLEnabled:    req.SSLEnabled,
			WhoisEnabled:  req.WhoisEnabled,
			ICPEnabled:    req.ICPEnabled,
			GoogleEnabled: req.GoogleEnabled,
			Remark:        req.Remark,
		}
		if p.Port > 0 {
			in.Port = p.Port // 单行 host:port 优先
		}
		// 单行写了 http(s):// 时以它为准（显式选了 tcp 则不覆盖）
		if p.Scheme != "" && strings.ToLower(strings.TrimSpace(req.Protocol)) != "tcp" {
			in.Protocol = p.Scheme
		}
		var d models.Domain
		applyDefaults(&in, &d)
		list = append(list, d)
	}

	if len(list) == 0 {
		utils.Success(c, gin.H{"created": 0, "skipped": len(skipped), "items": skipped})
		return
	}
	if err := db.BatchCreate(&list); err != nil {
		utils.Fail500(c, "批量创建失败")
		return
	}
	utils.Success(c, gin.H{"created": len(list), "skipped": len(skipped), "items": skipped})
}

type parsedTarget struct {
	Domain string // host（已小写）
	Port   int    // 0 表示该行没写端口
	Path   string // 探测路径，默认 "/"
	Scheme string // http / https；空表示该行没写协议
}

// parseTargetLines 解析批量输入文本。
// 每行支持：纯域名、域名+路径、完整 URL、host:端口，路径与协议都会保留。
func parseTargetLines(text string) []parsedTarget {
	out := make([]parsedTarget, 0, 16)

	// 先按行处理，逐行去掉 # 注释，再按逗号 / 分号 / 空格切分。
	// 这样 "# 备注说明" 这种带空格的注释不会把「备注说明」当成域名。
	for _, line := range strings.Split(text, "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		tokens := strings.FieldsFunc(line, func(r rune) bool {
			return r == '\r' || r == ',' || r == '，' ||
				r == ';' || r == '；' || r == ' ' || r == '\t'
		})
		for _, raw := range tokens {
			s := strings.TrimSpace(raw)
			if s == "" {
				continue
			}
			p := parseTarget(s)
			if p.Host == "" {
				continue
			}
			out = append(out, parsedTarget{Domain: p.Host, Port: p.Port, Path: p.Path, Scheme: p.Scheme})
		}
	}
	return out
}

// BatchSearch POST /api/domains/batch-search
// 批量搜索模态框专用：返回命中记录 + 未命中关键词
func (dc *DomainController) BatchSearch(c *gin.Context) {
	var req struct {
		Keywords []string `json:"keywords"`
		Fuzzy    bool     `json:"fuzzy"`
		Lines    string   `json:"lines"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Fail400(c, "参数错误")
		return
	}
	keywords := req.Keywords
	if strings.TrimSpace(req.Lines) != "" {
		for _, p := range parseTargetLines(req.Lines) {
			keywords = append(keywords, p.Domain)
		}
	}
	list, missing, err := db.DomainDAOInst.BatchSearch(keywords, req.Fuzzy)
	if err != nil {
		utils.Fail400(c, err.Error())
		return
	}
	utils.Success(c, gin.H{
		"list":    list,
		"matched": len(list),
		"missing": missing,
	})
}

// Update PUT /api/domains/:id
// 只更新请求中显式传入的字段，避免误清零
func (dc *DomainController) Update(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	var in domainInput
	if err := c.ShouldBindJSON(&in); err != nil {
		utils.Fail400(c, "参数错误")
		return
	}
	if in.Domain != "" && strings.TrimSpace(in.Domain) == "" {
		utils.Fail400(c, "检测目标不能为空")
		return
	}

	fields := make(map[string]interface{})
	if in.GroupID > 0 {
		fields["group_id"] = in.GroupID
	}
	if strings.TrimSpace(in.Domain) != "" {
		parts := parseTarget(in.Domain)
		if parts.Host == "" {
			utils.Fail400(c, "检测目标不能为空")
			return
		}
		// 唯一性校验：排除自身
		if exists, err := db.DomainDAOInst.ExistsName(parts.Host, id); err != nil {
			utils.Fail500(c, "查询失败")
			return
		} else if exists {
			utils.Fail400(c, "该检测目标已存在："+parts.Host)
			return
		}
		fields["domain"] = parts.Host
		fields["target_kind"] = "domain"
		if net.ParseIP(parts.Host) != nil {
			fields["target_kind"] = "ip"
		}
		// 输入里带了路径/端口/协议就一起更新
		if parts.HasPath {
			fields["path"] = parts.Path
		}
		if parts.Port > 0 {
			fields["port"] = parts.Port
		}
		if parts.Scheme != "" && strings.ToLower(strings.TrimSpace(in.Protocol)) != "tcp" {
			fields["protocol"] = parts.Scheme
		}
	}
	// 单独传的路径（域名里没带路径时才生效，避免覆盖用户粘贴的 URL 路径）
	if v := strings.TrimSpace(in.Path); v != "" {
		if _, ok := fields["path"]; !ok {
			fields["path"] = normalizePath(v)
		}
	}
	if in.Protocol != "" {
		p := strings.ToLower(strings.TrimSpace(in.Protocol))
		if !validProtocol(p) {
			utils.Fail400(c, "检测类型只能是 tcp/http/https")
			return
		}
		// URL 里显式写的 scheme 优先
		if _, ok := fields["protocol"]; !ok {
			fields["protocol"] = p
		}
	}
	if in.Port > 0 {
		// URL 里显式写的端口优先
		if _, ok := fields["port"]; !ok {
			fields["port"] = in.Port
		}
	}
	if in.CheckEnabled != nil {
		fields["check_enabled"] = *in.CheckEnabled
	}
	if in.SSLEnabled != nil {
		fields["ssl_enabled"] = *in.SSLEnabled
	}
	if in.WhoisEnabled != nil {
		fields["whois_enabled"] = *in.WhoisEnabled
	}
	if in.ICPEnabled != nil {
		fields["icp_enabled"] = *in.ICPEnabled
	}
	if in.GoogleEnabled != nil {
		fields["google_enabled"] = *in.GoogleEnabled
	}
	if in.Remark != nil {
		fields["remark"] = *in.Remark
	}
	if len(fields) == 0 {
		utils.Fail400(c, "没有需要更新的字段")
		return
	}
	if err := db.Update(&models.Domain{}, id, fields); err != nil {
		utils.Fail500(c, "更新失败")
		return
	}
	utils.SuccessMsg(c, "更新成功")
}

// BatchUpdate PUT /api/domains/batch（通用批量修改，带字段白名单）
func (dc *DomainController) BatchUpdate(c *gin.Context) {
	var req struct {
		IDs    []int                  `json:"ids"`
		Fields map[string]interface{} `json:"fields"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		utils.Fail400(c, "ids不能为空")
		return
	}
	fields := make(map[string]interface{})
	for k, v := range req.Fields {
		if domainBatchFields[k] {
			fields[k] = v
		}
	}
	if len(fields) == 0 {
		utils.Fail400(c, "没有可修改的字段")
		return
	}
	if err := db.BatchUpdate(&models.Domain{}, req.IDs, fields); err != nil {
		utils.Fail500(c, "批量更新失败")
		return
	}
	utils.SuccessMsg(c, "批量更新成功")
}

// BatchUpdateGroup PUT /api/domains/batch-group
// 批量修改分组
func (dc *DomainController) BatchUpdateGroup(c *gin.Context) {
	var req struct {
		IDs     []int `json:"ids"`
		GroupID int   `json:"group_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 || req.GroupID <= 0 {
		utils.Fail400(c, "ids 和 group_id 不能为空")
		return
	}
	var g models.Group
	if db.DB().First(&g, req.GroupID).Error != nil {
		utils.Fail400(c, "分组不存在")
		return
	}
	if err := db.BatchUpdate(&models.Domain{}, req.IDs, map[string]interface{}{"group_id": req.GroupID}); err != nil {
		utils.Fail500(c, "批量修改分组失败")
		return
	}
	utils.SuccessMsg(c, "批量修改分组成功")
}

// BatchUpdateChecks PUT /api/domains/batch-checks
// 批量修改选中域名的检测开关：状态检测 / SSL / WHOIS / ICP / GOOGLE
func (dc *DomainController) BatchUpdateChecks(c *gin.Context) {
	var req struct {
		IDs           []int  `json:"ids"`
		CheckEnabled  *int   `json:"check_enabled"`
		SSLEnabled    *int   `json:"ssl_enabled"`
		WhoisEnabled  *int   `json:"whois_enabled"`
		ICPEnabled    *int   `json:"icp_enabled"`
		GoogleEnabled *int   `json:"google_enabled"`
		Protocol      string `json:"protocol"`
		Port          int    `json:"port"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		utils.Fail400(c, "ids不能为空")
		return
	}
	fields := make(map[string]interface{})
	if req.CheckEnabled != nil {
		fields["check_enabled"] = *req.CheckEnabled
	}
	if req.SSLEnabled != nil {
		fields["ssl_enabled"] = *req.SSLEnabled
	}
	if req.WhoisEnabled != nil {
		fields["whois_enabled"] = *req.WhoisEnabled
	}
	if req.ICPEnabled != nil {
		fields["icp_enabled"] = *req.ICPEnabled
	}
	if req.GoogleEnabled != nil {
		fields["google_enabled"] = *req.GoogleEnabled
	}
	if req.Protocol != "" {
		if !validProtocol(req.Protocol) {
			utils.Fail400(c, "检测类型只能是 tcp/http/https")
			return
		}
		fields["protocol"] = req.Protocol
		if req.Port > 0 {
			fields["port"] = req.Port
		}
	}
	if len(fields) == 0 {
		utils.Fail400(c, "请至少选择一个检测开关")
		return
	}
	if err := db.BatchUpdate(&models.Domain{}, req.IDs, fields); err != nil {
		utils.Fail500(c, "批量修改检测开关失败")
		return
	}
	utils.SuccessMsg(c, "批量修改检测开关成功")
}

// Delete DELETE /api/domains/:id
func (dc *DomainController) Delete(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	if err := db.Delete(&models.Domain{}, id); err != nil {
		utils.Fail500(c, "删除失败")
		return
	}
	utils.SuccessMsg(c, "删除成功")
}

// BatchDelete DELETE /api/domains/batch
func (dc *DomainController) BatchDelete(c *gin.Context) {
	ids := utils.IDsFromBody(c)
	if len(ids) == 0 {
		utils.Fail400(c, "ids不能为空")
		return
	}
	if err := db.BatchDelete(&models.Domain{}, ids); err != nil {
		utils.Fail500(c, "批量删除失败")
		return
	}
	utils.SuccessMsg(c, "批量删除成功")
}

// Export GET /api/domains/export
// 沿用列表页的全部组合筛选条件，导出的就是当前看到的数据
func (dc *DomainController) Export(c *gin.Context) {
	list, err := db.DomainDAOInst.AllForExport(domainFilterFromGin(c))
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	rows := domainExportRows(list)

	format := c.DefaultQuery("format", "csv")
	if format == "json" {
		file, err := db.ExportJSON(rows)
		if err != nil {
			utils.Fail500(c, "导出失败")
			return
		}
		defer os.Remove(file)
		c.FileAttachment(file, "domains.json")
		return
	}

	headers := []string{
		"ID", "检测目标", "探测路径", "目标类型", "所属组", "检测类型", "端口",
		"状态检测", "检测结果", "状态码",
		"SSL检测", "证书倒计天数", "证书过期时间",
		"WHOIS检测", "域名到期天数", "域名过期时间",
		"ICP检测", "是否备案", "备案号",
		"GOOGLE检测", "是否爆红",
		"备注", "创建时间",
	}
	fields := []string{
		"id", "domain", "path", "target_kind", "group", "protocol", "port",
		"check_enabled", "check_status", "http_status_code",
		"ssl_enabled", "ssl_days_left", "ssl_not_after",
		"whois_enabled", "whois_days_left", "domain_expire_at",
		"icp_enabled", "icp_filed", "icp_number",
		"google_enabled", "google_safe",
		"remark", "created_at",
	}
	file, err := db.ExportCSV(rows, headers, fields)
	if err != nil {
		utils.Fail500(c, "导出失败")
		return
	}
	defer os.Remove(file)
	c.FileAttachment(file, "domains.csv")
}

func onoff(v int) string {
	if v == 1 {
		return "启用"
	}
	return "关闭"
}

func triState(v int) string {
	switch v {
	case 1:
		return "正常/是"
	case 0:
		return "异常/否"
	default:
		return "未检测"
	}
}

func domainExportRows(list []models.Domain) []map[string]interface{} {
	rows := make([]map[string]interface{}, 0, len(list))
	for _, d := range list {
		gname := "-"
		if d.Group != nil {
			gname = d.Group.Name
		}
		rows = append(rows, map[string]interface{}{
			"id":               d.ID,
			"domain":           d.Domain,
			"path":             d.Path,
			"target_kind":      d.TargetKind,
			"group":            gname,
			"protocol":         strings.ToUpper(d.Protocol),
			"port":             d.Port,
			"check_enabled":    onoff(d.CheckEnabled),
			"check_status":     triState(d.CheckStatus),
			"http_status_code": d.HTTPStatusCode,
			"ssl_enabled":      onoff(d.SSLEnabled),
			"ssl_days_left":    d.SSLDaysLeft,
			"ssl_not_after":    utils.FmtTime(d.SSLNotAfter),
			"whois_enabled":    onoff(d.WhoisEnabled),
			"whois_days_left":  d.WhoisDaysLeft,
			"domain_expire_at": utils.FmtTime(d.DomainExpireAt),
			"icp_enabled":      onoff(d.ICPEnabled),
			"icp_filed":        triState(d.ICPFiled),
			"icp_number":       d.ICPNumber,
			"google_enabled":   onoff(d.GoogleEnabled),
			"google_safe":      triState(d.GoogleSafe),
			"remark":           d.Remark,
			"created_at":       d.CreatedAt.Format("2006-01-02 15:04:05"),
		})
	}
	return rows
}
