// Package db — 管理员 DAO
package db

import (
	"enterprise-admin/models"

	"golang.org/x/crypto/bcrypt"
)

// AdminDAO 管理员数据访问
type AdminDAO struct{}

// AdminDAOInst 包级实例，方便调用
var AdminDAOInst = AdminDAO{}

// FindByUsername 按用户名查询
func (AdminDAO) FindByUsername(username string) (*models.Admin, error) {
	var a models.Admin
	err := DB().Where("username = ?", username).First(&a).Error
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// FindByID 按ID查询
func (AdminDAO) FindByID(id int) (*models.Admin, error) {
	var a models.Admin
	err := DB().First(&a, id).Error
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// CreateAdmin 创建管理员
func (AdminDAO) CreateAdmin(username, password, email string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	a := models.Admin{
		Username: username,
		Password: string(hash),
		Email:    email,
		Status:   1,
	}
	return DB().Create(&a).Error
}

// UpdatePassword 更新密码
func (AdminDAO) UpdatePassword(id int, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return DB().Model(&models.Admin{}).Where("id = ?", id).
		Update("password", string(hash)).Error
}

// UpdateMFA 更新 MFA 状态和密钥
func (AdminDAO) UpdateMFA(id int, enabled int, secret string) error {
	return DB().Model(&models.Admin{}).Where("id = ?", id).
		Updates(map[string]interface{}{
			"mfa_enabled": enabled,
			"mfa_secret":  secret,
		}).Error
}

// UpdateLastLogin 更新最后登录时间
func (AdminDAO) UpdateLastLogin(id int) error {
	return DB().Model(&models.Admin{}).Where("id = ?", id).
		Update("last_login", gormNowExpr()).Error
}

// AdminExists 检查是否已有管理员
func (AdminDAO) AdminExists() bool {
	var c int
	DB().Model(&models.Admin{}).Count(&c)
	return c > 0
}
