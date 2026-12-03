// Package services — 检测执行器（TCP / HTTP(S) / SSL 真实实现 + WHOIS/ICP/GOOGLE 三类占位）
//
// 设计约定（方便二开）：
//   - 每个检测函数都是纯函数：输入一条 models.Domain，输出一个 CheckOutcome
//   - CheckOutcome.Fields 是需要回写 domains 表的「最新结果」字段，
//     完整历史则由 task.go 统一写入 check_results 表
//   - checkWHOIS / checkICP / checkGoogle 目前是显式占位函数，统一返回 pending，
//     并已把各自的专属结果列（whois_days_left / icp_filed / google_safe 等）初始化为「未检测」。
//     二开时只改这三个函数体，调度、并发、日志、落库、回写都不需要动
package services

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"enterprise-admin/models"
)

// CheckOutcome 单个目标的一次检测结果
//
// 通用列（StatusCode / DaysLeft / Message）服务 TCP、HTTP(S)、SSL；
// 下面 5 个专属列与 check_results 表新增列一一对应，由 task.go 直接写入历史记录。
// 占位检测阶段这些列保持 -1 / nil / 空，页面显示「未检测」。
type CheckOutcome struct {
	Result     string                 `json:"result"`      // success=正常 fail=异常 error=检测出错 pending=占位
	StatusCode int                    `json:"status_code"` // HTTP(S) 状态码；非 HTTP 检测为 0
	DaysLeft   int                    `json:"days_left"`   // 通用剩余天数（证书 / 域名）；无则 -1
	Message    string                 `json:"message"`     // 结果说明
	Fields     map[string]interface{} `json:"-"`           // 回写 domains 表的最新值

	// WHOIS / ICP / GOOGLE 专属结果
	WhoisDaysLeft  int        `json:"whois_days_left"`  // -1=未检测
	DomainExpireAt *time.Time `json:"domain_expire_at"` // 域名过期时间
	ICPFiled       int        `json:"icp_filed"`        // -1=未知 0=未备案 1=已备案
	ICPNumber      string     `json:"icp_number"`       // 备案号
	GoogleSafe     int        `json:"google_safe"`      // -1=未知 0=爆红 1=安全
}

func newOutcome() CheckOutcome {
	return CheckOutcome{
		Result: "error", StatusCode: 0, DaysLeft: -1,
		WhoisDaysLeft: -1, ICPFiled: -1, GoogleSafe: -1,
		Fields: map[string]interface{}{},
	}
}

// ===== 地址处理 =====

// cleanHost 规范化目标：容错去掉 http(s)://、路径、查询串、方括号
func cleanHost(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	return strings.Trim(strings.TrimSpace(s), "[]")
}

// targetLabel 展示用目标名：域名 + 非根路径（如 example.com/api/health）
func targetLabel(d models.Domain) string {
	if p := strings.TrimSpace(d.Path); p != "" && p != "/" {
		return d.Domain + p
	}
	return d.Domain
}

// hostAndPort 返回规范化 host 与实际端口。
// 端口优先级：Domain 字段内嵌的端口 > 显式传入的 port > 80。
// IPv6 裸地址会被保留，交由 net.JoinHostPort 加方括号。
func hostAndPort(d models.Domain, port int) (string, int) {
	host := cleanHost(d.Domain)
	if port <= 0 || port > 65535 {
		port = 80
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		if n, e := strconv.Atoi(p); e == nil && n > 0 && n <= 65535 {
			return h, n
		}
		host = h
	}
	return host, port
}

func joinAddr(d models.Domain, port int) string {
	h, p := hostAndPort(d, port)
	return net.JoinHostPort(h, strconv.Itoa(p))
}

// ===== 1. TCP 端口探测 =====

// checkTCP 用 net.DialTimeout 判断端口是否可连接
func checkTCP(d models.Domain, timeout time.Duration) CheckOutcome {
	o := newOutcome()
	addr := joinAddr(d, d.Port)

	start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, timeout)
	cost := int(time.Since(start).Milliseconds())
	o.Fields["http_response_ms"] = cost
	o.Fields["http_status_code"] = 0

	if err != nil {
		o.Result = "fail"
		o.Fields["check_status"] = 0
		o.Message = fmt.Sprintf("TCP 端口不可达 %s（%dms）：%v", addr, cost, err)
		return o
	}
	conn.Close()

	o.Result = "success"
	o.Fields["check_status"] = 1
	o.Message = fmt.Sprintf("TCP 连接成功 %s（%dms）", addr, cost)
	return o
}

// ===== 2. HTTP / HTTPS 状态码检测 =====

// checkHTTP 发起 GET 请求，状态码 200~399 视为正常，其余为异常。
// 不跟随重定向（否则 3xx 会被吞掉），不做证书校验（证书有效性由 ssl_check 负责）。
func checkHTTP(d models.Domain, timeout time.Duration) CheckOutcome {
	o := newOutcome()

	scheme := strings.ToLower(strings.TrimSpace(d.Protocol))
	if scheme != "https" {
		scheme = "http"
	}
	defPort := 80
	if scheme == "https" {
		defPort = 443
	}
	port := d.Port
	// 新建域名默认 port=80；若协议改为 https 而端口未改，自动按 443 探测
	if port <= 0 || port > 65535 || (scheme == "https" && port == 80) {
		port = defPort
	}
	// 请求路径：默认 "/"，支持用户在域名管理里配置 /api/health 这类子路径
	path := strings.TrimSpace(d.Path)
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	url := scheme + "://" + joinAddr(d, port) + path

	transport := &http.Transport{
		Proxy:             nil, // 不走系统代理，避免内网目标被代理干扰
		DisableKeepAlives: true,
		DialContext:       (&net.Dialer{Timeout: timeout}).DialContext,
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, // 证书过期/自签也要能拿到状态码
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Timeout:       timeout,
		Transport:     transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		o.Message = "构造请求失败：" + err.Error()
		o.Fields["check_status"] = 0
		o.Fields["http_status_code"] = 0
		return o
	}
	req.Header.Set("User-Agent", "enterprise-admin-healthcheck/1.0")

	start := time.Now()
	resp, err := client.Do(req)
	cost := int(time.Since(start).Milliseconds())
	if err != nil {
		o.Result = "error"
		o.Message = fmt.Sprintf("请求失败 %s（%dms）：%v", url, cost, err)
		o.Fields["check_status"] = 0
		o.Fields["http_status_code"] = 0
		o.Fields["http_response_ms"] = cost
		return o
	}
	defer resp.Body.Close()

	o.StatusCode = resp.StatusCode
	o.Fields["http_status_code"] = resp.StatusCode
	o.Fields["http_response_ms"] = cost
	if resp.StatusCode >= 200 && resp.StatusCode <= 399 {
		o.Result = "success"
		o.Fields["check_status"] = 1
		o.Message = fmt.Sprintf("HTTP %d 正常（%dms）%s", resp.StatusCode, cost, url)
	} else {
		o.Result = "fail"
		o.Fields["check_status"] = 0
		o.Message = fmt.Sprintf("HTTP %d 异常（%dms）%s", resp.StatusCode, cost, url)
	}
	return o
}

// ===== 3. SSL 证书检测 =====

// checkSSL 通过 TLS 握手读取服务端证书，记录生效/到期时间与剩余天数。
// 使用 InsecureSkipVerify 是为了能读取已过期、自签名或域名不匹配的证书内容。
func checkSSL(d models.Domain, timeout time.Duration) CheckOutcome {
	o := newOutcome()

	// SSL 探测端口：显式设置的非 80 自定义端口优先，其余统一 443
	port := d.Port
	if port <= 0 || port == 80 || port > 65535 {
		port = 443
	}
	host, realPort := hostAndPort(d, port)
	addr := net.JoinHostPort(host, strconv.Itoa(realPort))

	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: timeout}, "tcp", addr, &tls.Config{
		InsecureSkipVerify: true,
		ServerName:         host,
	})
	if err != nil {
		o.Result = "error"
		o.Message = fmt.Sprintf("TLS 握手失败 %s：%v", addr, err)
		o.Fields["ssl_days_left"] = -1
		return o
	}
	defer conn.Close()

	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		o.Result = "error"
		o.Message = "未获取到服务端证书 " + addr
		o.Fields["ssl_days_left"] = -1
		return o
	}
	cert := certs[0]
	days := int(time.Until(cert.NotAfter).Hours() / 24)
	issuer := cert.Issuer.CommonName
	if issuer == "" {
		issuer = "未知颁发者"
	}

	o.DaysLeft = days
	o.Fields["ssl_not_before"] = cert.NotBefore
	o.Fields["ssl_not_after"] = cert.NotAfter
	o.Fields["ssl_days_left"] = days

	base := fmt.Sprintf("证书剩余 %d 天（%s ~ %s），颁发者 %s，地址 %s",
		days, cert.NotBefore.Format("2006-01-02"), cert.NotAfter.Format("2006-01-02"), issuer, addr)
	if days < 0 {
		o.Result = "fail"
		o.Message = "证书已过期：" + base
	} else {
		o.Result = "success"
		o.Message = base
		if days <= 30 {
			o.Message += "（即将到期，请关注续期）"
		}
	}
	return o
}

// ===== 4. 三类占位检测：WHOIS / ICP / GOOGLE =====

// placeholderOutcome 生成统一的占位结果（pending）。
// 专属结果列由 newOutcome 初始化为「未检测」，Fields 为空 → 不回写 domains 表，
// 因此不会把历史真实值覆盖成占位值。
func placeholderOutcome(name, taskType, target string) CheckOutcome {
	o := newOutcome()
	o.Result = "pending"
	o.DaysLeft = -1
	o.Message = fmt.Sprintf("【占位】%s（%s）尚未接入真实检测逻辑，本次结果 pending；目标 %s。二开位置：services/checkers.go → checkXxx",
		name, taskType, target)
	return o
}

// checkWHOIS 占位：WHOIS / RDAP 域名到期检测
//
// 二开填入点（替换函数体即可，调度/并发/落库/回写全部不用改）：
//  1. 用 WHOIS 或 RDAP 查询 cleanHost(d.Domain)，解析出过期时间 expireAt
//  2. days := int(time.Until(expireAt).Hours() / 24)
//  3. 设置 o.Result = "success" / "fail" / "error"、o.Message
//  4. 设置 o.DaysLeft = days、o.WhoisDaysLeft = days、o.DomainExpireAt = &expireAt
//  5. o.Fields["whois_days_left"] = days；o.Fields["domain_expire_at"] = expireAt
func checkWHOIS(d models.Domain, _ time.Duration) CheckOutcome {
	return placeholderOutcome("WHOIS 到期检测", "whois_check", cleanHost(d.Domain))
}

// checkICP 占位：ICP 备案查询
//
// 二开填入点：
//  1. 调用工信部或第三方备案查询接口，得到是否备案 filed、备案号 number
//  2. 设置 o.Result = "success" / "fail" / "error"、o.Message
//  3. 设置 o.ICPFiled = 1/0、o.ICPNumber = number
//  4. o.Fields["icp_filed"] = o.ICPFiled；o.Fields["icp_number"] = number
func checkICP(d models.Domain, _ time.Duration) CheckOutcome {
	return placeholderOutcome("ICP 备案检测", "icp_check", cleanHost(d.Domain))
}

// checkGoogle 占位：Google Safe Browsing 爆红检测
//
// 二开填入点：
//  1. 调用 Google Safe Browsing API（需 API Key）查询 cleanHost(d.Domain)
//  2. 设置 o.Result = "success"（安全）/ "fail"（爆红）/ "error"、o.Message
//  3. 设置 o.GoogleSafe = 1/0
//  4. o.Fields["google_safe"] = o.GoogleSafe
func checkGoogle(d models.Domain, _ time.Duration) CheckOutcome {
	return placeholderOutcome("GOOGLE 爆红检测", "google_check", cleanHost(d.Domain))
}

// checkerFor 按任务类型返回检测函数，返回 nil 表示未知类型
func checkerFor(taskType string, timeout time.Duration) func(models.Domain) CheckOutcome {
	switch taskType {
	case "tcp_check":
		return func(d models.Domain) CheckOutcome { return checkTCP(d, timeout) }
	case "http_check":
		return func(d models.Domain) CheckOutcome { return checkHTTP(d, timeout) }
	case "ssl_check":
		return func(d models.Domain) CheckOutcome { return checkSSL(d, timeout) }
	case "whois_check":
		return func(d models.Domain) CheckOutcome { return checkWHOIS(d, timeout) }
	case "icp_check":
		return func(d models.Domain) CheckOutcome { return checkICP(d, timeout) }
	case "google_check":
		return func(d models.Domain) CheckOutcome { return checkGoogle(d, timeout) }
	default:
		return nil
	}
}

// ===== 有限并发执行 =====

// runChecks 并发检测全部目标，结果按输入顺序返回；单个目标 panic 不影响整批
func runChecks(rows []models.Domain, fn func(models.Domain) CheckOutcome, concurrency int) []CheckOutcome {
	out := make([]CheckOutcome, len(rows))
	if len(rows) == 0 {
		return out
	}
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > len(rows) {
		concurrency = len(rows)
	}

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i := range rows {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[idx] = safeCheck(fn, rows[idx])
		}(i)
	}
	wg.Wait()
	return out
}

func safeCheck(fn func(models.Domain) CheckOutcome, d models.Domain) (o CheckOutcome) {
	o = newOutcome()
	defer func() {
		if r := recover(); r != nil {
			o = newOutcome()
			o.Message = fmt.Sprintf("检测过程异常：%v", r)
		}
	}()
	return fn(d)
}
