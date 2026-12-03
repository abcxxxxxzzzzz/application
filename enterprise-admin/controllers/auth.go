// Package controllers — 认证（登录 + MFA）
package controllers

import (
	"net/http"
	"strings"
	"time"

	"enterprise-admin/dao/db"
	"enterprise-admin/models"
	"enterprise-admin/services"
	"enterprise-admin/utils"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// AuthController 认证控制器
type AuthController struct {
	jwtSvc  *services.JWTService
	mfaSvc  *services.MFAService
	session services.SessionService
}

// NewAuthController 构造
func NewAuthController(jwt *services.JWTService, mfa *services.MFAService) *AuthController {
	return &AuthController{jwtSvc: jwt, mfaSvc: mfa, session: services.SessionService{}}
}

// LoginPage GET /login
func (ac *AuthController) LoginPage(c *gin.Context) {
	c.HTML(http.StatusOK, "login.html", gin.H{})
}

// MFAPage GET /mfa — MFA 验证页面
func (ac *AuthController) MFAPage(c *gin.Context) {
	c.HTML(http.StatusOK, "mfa.html", gin.H{})
}

// AccountPage GET /account — 账户设置（修改密码）
func (ac *AuthController) AccountPage(c *gin.Context) {
	c.HTML(http.StatusOK, "account.html", gin.H{
		"username": getUsername(c), "activePage": "account",
	})
}

// ChangePassword POST /api/account/password
// 必须提供当前密码（校验通过），并两次输入一致的新密码
func (ac *AuthController) ChangePassword(c *gin.Context) {
	var req struct {
		OldPassword     string `json:"old_password"`
		NewPassword     string `json:"new_password"`
		ConfirmPassword string `json:"confirm_password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Fail400(c, "参数错误")
		return
	}

	// 密码不做 Trim（空格可能是密码的一部分），只拒绝空值/纯空白
	if strings.TrimSpace(req.OldPassword) == "" {
		utils.Fail400(c, "请输入当前密码")
		return
	}
	if strings.TrimSpace(req.NewPassword) == "" {
		utils.Fail400(c, "请输入新密码")
		return
	}
	if req.NewPassword != req.ConfirmPassword {
		utils.Fail400(c, "两次输入的新密码不一致")
		return
	}
	if n := len([]rune(req.NewPassword)); n < 8 {
		utils.Fail400(c, "新密码至少 8 位")
		return
	}
	if len(req.NewPassword) > 72 {
		utils.Fail400(c, "新密码过长（bcrypt 最多 72 字节）")
		return
	}
	if req.NewPassword == req.OldPassword {
		utils.Fail400(c, "新密码不能与当前密码相同")
		return
	}

	v, ok := c.Get("admin_id")
	if !ok {
		utils.Fail401(c, "请先登录")
		return
	}
	id, _ := v.(int)
	admin, err := db.AdminDAOInst.FindByID(id)
	if err != nil {
		utils.Fail401(c, "用户不存在")
		return
	}

	// 1) 先校验旧密码
	if err := bcrypt.CompareHashAndPassword([]byte(admin.Password), []byte(req.OldPassword)); err != nil {
		utils.Fail400(c, "当前密码不正确")
		return
	}

	// 2) 写入新密码（bcrypt）
	if err := db.AdminDAOInst.UpdatePassword(id, req.NewPassword); err != nil {
		utils.Fail500(c, "修改失败")
		return
	}

	utils.SuccessMsg(c, "密码修改成功，下次登录请使用新密码")
}

// Login POST /api/login
// 步骤: 1.验证账号密码 → 2.判断是否需要MFA → 3.签发token(未验证MFA则mfa=false)
func (ac *AuthController) Login(c *gin.Context) {
	var req struct {
		Username string `json:"username" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Fail400(c, "参数错误")
		return
	}

	// 防暴力破解
	ip := c.ClientIP()
	attempts := ac.session.GetLoginAttempt(ip)
	if attempts >= 5 {
		utils.Fail(c, 429, "登录尝试过多，请15分钟后再试")
		return
	}

	admin, err := db.AdminDAOInst.FindByUsername(req.Username)
	if err != nil {
		ac.session.SetLoginAttempt(ip)
		utils.Fail401(c, "用户名或密码错误")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(admin.Password), []byte(req.Password)); err != nil {
		ac.session.SetLoginAttempt(ip)
		utils.Fail401(c, "用户名或密码错误")
		return
	}

	if admin.Status == 0 {
		utils.Fail(c, 403, "账号已禁用")
		return
	}

	// 密码验证通过
	mfaRequired := admin.MFAEnabled == 1

	// 签发 token（MFA 未验证则 mfa=false）
	token, err := ac.jwtSvc.GenerateToken(admin.ID, admin.Username, !mfaRequired)
	if err != nil {
		utils.Fail500(c, "生成令牌失败")
		return
	}

	// 更新登录时间
	db.AdminDAOInst.UpdateLastLogin(admin.ID)

	// 存储 session
	ac.session.Set(admin.ID, token)

	// 设置 Cookie
	c.SetCookie("token", token, 86400, "/", "", false, true)

	if mfaRequired {
		c.JSON(http.StatusOK, gin.H{
			"code":        0,
			"msg":         "需要MFA二次验证",
			"require_mfa": true,
			"token":       token,
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":     0,
		"msg":      "登录成功",
		"token":    token,
		"username": admin.Username,
	})
}

// MFAVerify POST /api/mfa/verify
// 验证 TOTP 验证码，重新签发 mfa=true 的 token
func (ac *AuthController) MFAVerify(c *gin.Context) {
	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Fail400(c, "请输入验证码")
		return
	}

	// 从 token 获取用户
	token, _ := c.Cookie("token")
	if token == "" {
		token = strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	}
	if token == "" {
		utils.Fail401(c, "请先登录")
		return
	}

	claims, err := ac.jwtSvc.ParseToken(token)
	if err != nil {
		utils.Fail401(c, "令牌无效")
		return
	}

	admin, err := db.AdminDAOInst.FindByID(claims.AdminID)
	if err != nil {
		utils.Fail401(c, "用户不存在")
		return
	}

	if admin.MFAEnabled == 0 {
		utils.SuccessMsg(c, "未开启MFA，无需验证")
		return
	}

	// 验证 TOTP 码
	if !ac.mfaSvc.ValidateCode(req.Code, admin.MFASecret) {
		utils.Fail(c, 400, "验证码错误")
		return
	}

	// 重新签发 mfa=true 的 token
	newToken, err := ac.jwtSvc.GenerateToken(admin.ID, admin.Username, true)
	if err != nil {
		utils.Fail500(c, "重新签发令牌失败")
		return
	}

	ac.session.Set(admin.ID, newToken)
	c.SetCookie("token", newToken, 86400, "/", "", false, true)

	utils.Success(c, gin.H{
		"token":    newToken,
		"username": admin.Username,
	})
}

// MFASetup POST /api/mfa/setup
// 生成 MFA 密钥和二维码 URL
func (ac *AuthController) MFASetup(c *gin.Context) {
	token, _ := c.Cookie("token")
	if token == "" {
		token = strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	}
	claims, err := ac.jwtSvc.ParseToken(token)
	if err != nil {
		utils.Fail401(c, "令牌无效")
		return
	}

	admin, err := db.AdminDAOInst.FindByID(claims.AdminID)
	if err != nil {
		utils.Fail401(c, "用户不存在")
		return
	}

	// 生成新的 secret
	secret, url, err := ac.mfaSvc.GenerateSecret(admin.Username)
	if err != nil {
		utils.Fail500(c, "生成密钥失败")
		return
	}

	// 保存到数据库（但还没开启，需要验证后才开启）
	db.AdminDAOInst.UpdateMFA(admin.ID, 0, secret)

	utils.Success(c, gin.H{
		"secret": secret,
		"url":    url,
	})
}

// MFAEnable POST /api/mfa/enable
// 验证验证码后正式开启 MFA
func (ac *AuthController) MFAEnable(c *gin.Context) {
	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Fail400(c, "请输入验证码")
		return
	}

	token, _ := c.Cookie("token")
	if token == "" {
		token = strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	}
	claims, err := ac.jwtSvc.ParseToken(token)
	if err != nil {
		utils.Fail401(c, "令牌无效")
		return
	}

	admin, err := db.AdminDAOInst.FindByID(claims.AdminID)
	if err != nil || admin.MFASecret == "" {
		utils.Fail(c, 400, "请先调用 /api/mfa/setup 生成密钥")
		return
	}

	if !ac.mfaSvc.ValidateCode(req.Code, admin.MFASecret) {
		utils.Fail(c, 400, "验证码错误")
		return
	}

	// 正式开启
	db.AdminDAOInst.UpdateMFA(admin.ID, 1, admin.MFASecret)

	// 重新签发 token（mfa=true）
	newToken, _ := ac.jwtSvc.GenerateToken(admin.ID, admin.Username, true)
	ac.session.Set(admin.ID, newToken)
	c.SetCookie("token", newToken, 86400, "/", "", false, true)

	utils.SuccessMsg(c, "MFA已开启")
}

// MFADisable POST /api/mfa/disable
func (ac *AuthController) MFADisable(c *gin.Context) {
	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Fail400(c, "请输入验证码")
		return
	}

	token, _ := c.Cookie("token")
	if token == "" {
		token = strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	}
	claims, err := ac.jwtSvc.ParseToken(token)
	if err != nil {
		utils.Fail401(c, "令牌无效")
		return
	}

	admin, err := db.AdminDAOInst.FindByID(claims.AdminID)
	if err != nil || admin.MFAEnabled == 0 {
		utils.Fail(c, 400, "MFA未开启")
		return
	}

	if !ac.mfaSvc.ValidateCode(req.Code, admin.MFASecret) {
		utils.Fail(c, 400, "验证码错误")
		return
	}

	db.AdminDAOInst.UpdateMFA(admin.ID, 0, "")
	utils.SuccessMsg(c, "MFA已关闭")
}

// Logout POST /api/logout
func (ac *AuthController) Logout(c *gin.Context) {
	c.SetCookie("token", "", -1, "/", "", false, true)
	if adminID, ok := c.Get("admin_id"); ok {
		ac.session.Del(adminID.(int))
	}
	utils.SuccessMsg(c, "已退出登录")
}

// DashboardData GET /api/dashboard
func (ac *AuthController) DashboardData(c *gin.Context) {
	var groups, domains, tasks, logs int
	db.DB().Model(&models.Group{}).Count(&groups)
	db.DB().Model(&models.Domain{}).Count(&domains)
	db.DB().Model(&models.Task{}).Count(&tasks)
	db.DB().Model(&models.RequestLog{}).Count(&logs)

	stats, _ := db.LogDAOInst.HourlyStats()
	recent, _ := db.LogDAOInst.RecentLogs(10)

	utils.Success(c, gin.H{
		"groups":  groups,
		"domains": domains,
		"tasks":   tasks,
		"logs":    logs,
		"stats":   stats,
		"recent":  recent,
	})
}

// InitAdmin 初始化默认管理员（首次启动）
func InitAdmin(cfgAdminUser, cfgAdminPass string) {
	if db.AdminDAOInst.AdminExists() {
		return
	}
	db.AdminDAOInst.CreateAdmin(cfgAdminUser, cfgAdminPass, "")
}

// _ 防止 time 未使用
var _ = time.Now
