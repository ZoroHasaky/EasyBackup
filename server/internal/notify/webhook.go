package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 事件（docs/03 §10.2）
const (
	EventBackupSuccess = "backup.success"
	EventBackupWarning = "backup.warning"
	EventBackupFailed  = "backup.failed"
	EventCheckFailed   = "check.failed"
	EventPruneFailed   = "prune.failed"
	EventScrubWarning  = "scrub.warning"
	EventScrubFailed   = "scrub.failed"
	EventTest          = "test"
)

// 级别
const (
	LevelInfo    = "info"
	LevelWarning = "warning"
	LevelError   = "error"
)

// Message 是一条通知。Text 是纯文本，多行。
type Message struct {
	Event string
	Level string
	Title string
	Text  string
	// Instance 是实例名，Plan 是任务名（校验、清理的通知是仓库名），供自定义请求体模板使用
	Instance string
	Plan     string
}

// sampleMessage 用于校验自定义请求体模板。
func sampleMessage() Message {
	return Message{Event: EventTest, Level: LevelInfo, Title: "EasyBackup", Text: "test", Instance: "easybackup", Plan: "plan"}
}

// request 是一个 Webhook 渠道要发出的 HTTP 请求。
type request struct {
	Method string
	URL    string
	Header http.Header
	Body   []byte
	// check 检查响应体：这几家出错时 HTTP 状态码也是 200，错误码在响应体里
	check func(body []byte) error
}

// buildRequest 按渠道类型生成请求。now 用于加签的时间戳。
func buildRequest(c *Channel, m Message, now time.Time) (*request, error) {
	text := m.Title + "\n\n" + m.Text
	r := &request{Method: http.MethodPost, Header: http.Header{"Content-Type": {"application/json"}}}
	var body any
	switch c.Type {
	case TypeWecom:
		// 企业微信群机器人：文本消息，content 最长 2048 字节
		r.URL = c.Secret.URL
		body = map[string]any{"msgtype": "text", "text": map[string]any{"content": truncate(text, 2048)}}
		r.check = errcodeCheck
	case TypeDingtalk:
		// 钉钉自定义机器人：文本消息。加签时在地址上加 timestamp（毫秒）和 sign
		u := c.Secret.URL
		if c.Secret.SignSecret != "" {
			ts := strconv.FormatInt(now.UnixMilli(), 10)
			sep := "&"
			if !strings.Contains(u, "?") {
				sep = "?"
			}
			u += sep + "timestamp=" + ts + "&sign=" + url.QueryEscape(dingtalkSign(ts, c.Secret.SignSecret))
		}
		r.URL = u
		body = map[string]any{"msgtype": "text", "text": map[string]any{"content": truncate(text, 18000)}}
		r.check = errcodeCheck
	case TypeFeishu:
		// 飞书自定义机器人：文本消息。签名校验时请求体里带 timestamp（秒）和 sign
		r.URL = c.Secret.URL
		b := map[string]any{"msg_type": "text", "content": map[string]any{"text": truncate(text, 18000)}}
		if c.Secret.SignSecret != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			b["timestamp"], b["sign"] = ts, feishuSign(ts, c.Secret.SignSecret)
		}
		body = b
		r.check = feishuCheck
	case TypeBark:
		// Bark 服务端 API V2：POST /push
		r.URL = c.Config.Server + "/push"
		b := map[string]any{"device_key": c.Secret.DeviceKey, "title": m.Title, "body": truncate(m.Text, 3000), "group": c.Config.Group}
		if c.Config.Group == "" {
			b["group"] = "EasyBackup"
		}
		if m.Level == LevelError {
			b["level"] = "timeSensitive"
		}
		body = b
		r.check = barkCheck
	case TypeTelegram:
		// Bot API 的 sendMessage，text 最长 4096 个字符
		r.URL = c.Config.Server + "/bot" + c.Secret.BotToken + "/sendMessage"
		body = map[string]any{"chat_id": c.Config.ChatID, "text": truncateRunes(text, 4096), "disable_web_page_preview": true}
		r.check = telegramCheck
	case TypeNtfy:
		// 以 JSON 发布：POST 到服务器的根地址，主题在请求体里
		r.URL = c.Config.Server + "/"
		b := map[string]any{"topic": c.Secret.Topic, "title": m.Title, "message": truncate(m.Text, 4000), "tags": []string{ntfyTag(m.Level)}}
		switch m.Level {
		case LevelError:
			b["priority"] = 4
		case LevelWarning:
			b["priority"] = 3
		default:
			b["priority"] = 2
		}
		body = b
		if c.Secret.Token != "" {
			r.Header.Set("Authorization", "Bearer "+c.Secret.Token)
		}
	case TypeWebhook:
		s, err := renderBody(c.Config.BodyTemplate, m)
		if err != nil {
			return nil, err
		}
		r.Method, r.URL, r.Body = c.Config.Method, c.Secret.URL, []byte(s)
		r.Header.Set("Content-Type", c.Config.ContentType)
		for k, v := range c.Secret.Headers {
			r.Header.Set(k, v)
		}
		return r, nil
	default:
		return nil, fmt.Errorf("channel type %s is not a webhook", c.Type)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	r.Body = b
	return r, nil
}

// dingtalkSign：把 timestamp + "\n" + 密钥 作为签名字符串，用密钥做 HmacSHA256，再 Base64。拼到地址上时再 URL 编码。
func dingtalkSign(ts, secret string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(ts + "\n" + secret))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// feishuSign：把 timestamp + "\n" + 密钥 作为 HmacSHA256 的密钥，对空数据计算，再 Base64。
func feishuSign(ts, secret string) string {
	h := hmac.New(sha256.New, []byte(ts+"\n"+secret))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func ntfyTag(level string) string {
	switch level {
	case LevelError:
		return "rotating_light"
	case LevelWarning:
		return "warning"
	}
	return "white_check_mark"
}

// errcodeCheck：企业微信、钉钉成功时是 {"errcode":0,"errmsg":"ok"}。
func errcodeCheck(body []byte) error {
	var r struct {
		Errcode *int   `json:"errcode"`
		Errmsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.Errcode == nil {
		return fmt.Errorf("unexpected response: %s", snippet(body))
	}
	if *r.Errcode != 0 {
		return fmt.Errorf("errcode %d: %s", *r.Errcode, r.Errmsg)
	}
	return nil
}

// feishuCheck：成功时 code 是 0（旧版的响应是 StatusCode 0）。
func feishuCheck(body []byte) error {
	var r struct {
		Code       *int   `json:"code"`
		Msg        string `json:"msg"`
		StatusCode *int   `json:"StatusCode"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("unexpected response: %s", snippet(body))
	}
	switch {
	case r.Code != nil && *r.Code != 0:
		return fmt.Errorf("code %d: %s", *r.Code, r.Msg)
	case r.Code == nil && (r.StatusCode == nil || *r.StatusCode != 0):
		return fmt.Errorf("unexpected response: %s", snippet(body))
	}
	return nil
}

// barkCheck：成功时是 {"code":200,"message":"success"}。
func barkCheck(body []byte) error {
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("unexpected response: %s", snippet(body))
	}
	if r.Code != http.StatusOK {
		return fmt.Errorf("code %d: %s", r.Code, r.Message)
	}
	return nil
}

// telegramCheck：成功时 ok 是 true。
func telegramCheck(body []byte) error {
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("unexpected response: %s", snippet(body))
	}
	if !r.OK {
		return fmt.Errorf("telegram: %s", r.Description)
	}
	return nil
}

// do 发出请求：HTTP 状态码不是 2xx、响应体里有错误码时返回错误。
func do(ctx context.Context, client *http.Client, r *request) error {
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		return err
	}
	req.Header = r.Header.Clone()
	req.Header.Set("User-Agent", "EasyBackup")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, snippet(body))
	}
	if r.check != nil {
		return r.check(body)
	}
	return nil
}

// snippet 截取响应体的开头放进错误信息。
func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	return truncateRunes(strings.ReplaceAll(s, "\n", " "), 200)
}

// truncate 把 s 截到不超过 n 个字节，不截断 UTF-8 字符，截掉时末尾加省略号。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	const ell = "…"
	cut := n - len(ell)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + ell
}

// truncateRunes 把 s 截到不超过 n 个字符。
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
