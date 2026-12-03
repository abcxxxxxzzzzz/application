// Package notify 外部通知渠道 (当前支持 Telegram Bot)。
package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Telegram Bot API 发送器。
type Telegram struct {
	client *http.Client
}

// NewTelegram 创建发送器。
func NewTelegram() *Telegram {
	return &Telegram{client: &http.Client{Timeout: 10 * time.Second}}
}

// tgResp Telegram API 响应。
type tgResp struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
}

// Send 发送 HTML 格式文本。
// token 形如 "123456:ABC-DEF..."，chatID 可以是负数（群/频道）。
func (t *Telegram) Send(ctx context.Context, token, chatID, text string) error {
	if strings.TrimSpace(token) == "" || strings.TrimSpace(chatID) == "" {
		return fmt.Errorf("notify: bot token 或 chat_id 为空")
	}
	endpoint := "https://api.telegram.org/bot" + token + "/sendMessage"
	form := url.Values{}
	form.Set("chat_id", chatID)
	form.Set("text", text)
	form.Set("parse_mode", "HTML")
	form.Set("disable_web_page_preview", "true")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint,
		strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("notify: telegram 请求失败: %w", err)
	}
	defer resp.Body.Close()

	var r tgResp
	_ = json.NewDecoder(resp.Body).Decode(&r)
	if resp.StatusCode != http.StatusOK || !r.OK {
		msg := r.Description
		if msg == "" {
			msg = resp.Status
		}
		return fmt.Errorf("notify: telegram 返回失败: %s", msg)
	}
	return nil
}
