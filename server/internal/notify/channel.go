// Package notify 管理通知渠道并发送通知（docs/03 §10）：SMTP 邮件；Webhook 的预设（企业微信、钉钉、飞书、Bark、
// Telegram、ntfy）和自定义。预设只是替用户填好地址格式和请求体，发送走同一段代码（webhook.go）。
package notify

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"text/template"
	"unicode/utf8"

	"easybackup/internal/apierr"
)

// 渠道类型
const (
	TypeSMTP     = "smtp"
	TypeWecom    = "wecom"
	TypeDingtalk = "dingtalk"
	TypeFeishu   = "feishu"
	TypeBark     = "bark"
	TypeTelegram = "telegram"
	TypeNtfy     = "ntfy"
	TypeWebhook  = "webhook"
)

// Types 是全部渠道类型，界面上按这个顺序列出。
var Types = []string{TypeSMTP, TypeWecom, TypeDingtalk, TypeFeishu, TypeBark, TypeTelegram, TypeNtfy, TypeWebhook}

// SMTP 的加密方式
const (
	SecuritySSL      = "ssl"
	SecuritySTARTTLS = "starttls"
	SecurityNone     = "none"
)

// 预设的默认服务器
const (
	DefaultBarkServer     = "https://api.day.app"
	DefaultNtfyServer     = "https://ntfy.sh"
	DefaultTelegramServer = "https://api.telegram.org"
)

// DefaultBodyTemplate 是自定义 Webhook 的默认请求体模板。
const DefaultBodyTemplate = `{"title": {{json .Title}}, "text": {{json .Text}}, "event": {{json .Event}}, "level": {{json .Level}}}`

// Config 是不敏感的字段，明文保存在 config_json 里，接口里原样返回。
type Config struct {
	// SMTP
	Host     string   `json:"host,omitempty"`
	Port     int      `json:"port,omitempty"`
	Security string   `json:"security,omitempty"`
	Username string   `json:"username,omitempty"`
	From     string   `json:"from,omitempty"`
	To       []string `json:"to,omitempty"`
	// Bark、ntfy、Telegram 的服务器地址（自建时改）
	Server string `json:"server,omitempty"`
	// Bark 的通知分组
	Group string `json:"group,omitempty"`
	// Telegram
	ChatID string `json:"chatId,omitempty"`
	// 自定义 Webhook
	Method       string `json:"method,omitempty"`
	ContentType  string `json:"contentType,omitempty"`
	BodyTemplate string `json:"bodyTemplate,omitempty"`
	// Summary 是列表里显示的概要（收件人、主机名），保存时生成：Webhook 地址里常带密钥，不能直接显示
	Summary string `json:"summary,omitempty"`
}

// Secret 是敏感的字段，整体 JSON 后加密保存在 secret_enc 里，接口里只返回哪些已设置。
type Secret struct {
	// SMTP 的密码
	Password string `json:"password,omitempty"`
	// 企业微信、钉钉、飞书、自定义 Webhook 的地址（地址里带 key 或 access_token）
	URL string `json:"url,omitempty"`
	// 钉钉的加签密钥、飞书的签名密钥
	SignSecret string `json:"signSecret,omitempty"`
	// Bark 的设备 Key
	DeviceKey string `json:"deviceKey,omitempty"`
	// Telegram 的 Bot Token
	BotToken string `json:"botToken,omitempty"`
	// ntfy 的主题（ntfy.sh 上知道主题就能订阅）和访问令牌
	Topic string `json:"topic,omitempty"`
	Token string `json:"token,omitempty"`
	// 自定义 Webhook 的请求头（可能带认证信息）
	Headers map[string]string `json:"headers,omitempty"`
}

// Set 返回已设置的敏感字段名，接口里代替字段值返回。
func (s Secret) Set() []string {
	out := []string{}
	for _, f := range []struct {
		name string
		set  bool
	}{
		{"password", s.Password != ""}, {"url", s.URL != ""}, {"signSecret", s.SignSecret != ""}, {"deviceKey", s.DeviceKey != ""},
		{"botToken", s.BotToken != ""}, {"topic", s.Topic != ""}, {"token", s.Token != ""}, {"headers", len(s.Headers) > 0},
	} {
		if f.set {
			out = append(out, f.name)
		}
	}
	return out
}

// values 返回要在日志里屏蔽的值。
func (s Secret) values() []string {
	out := []string{s.Password, s.SignSecret, s.DeviceKey, s.BotToken, s.Topic, s.Token}
	if s.URL != "" {
		// 整个地址和其中的查询参数值（access_token、key）
		out = append(out, s.URL)
		if u, err := url.Parse(s.URL); err == nil {
			for _, vs := range u.Query() {
				out = append(out, vs...)
			}
		}
	}
	for _, v := range s.Headers {
		// 也登记 "Bearer xxx" 这类值里最后的部分
		out = append(out, v)
		if f := strings.Fields(v); len(f) > 1 {
			out = append(out, f[len(f)-1])
		}
	}
	return out
}

// Channel 是一个通知渠道的全部内容（凭据已解密）。
type Channel struct {
	ID      string
	Name    string
	Type    string
	Enabled bool
	Config  Config
	Secret  Secret
	// CreatedAt、UpdatedAt 是 UTC 毫秒时间戳
	CreatedAt int64
	UpdatedAt int64
}

// 业务错误码
var (
	ErrNotFound  = apierr.NotFound("notification channel not found")
	ErrNameTaken = apierr.New(http.StatusConflict, "channel_name_taken", "a notification channel with this name already exists")
)

func invalid(field, msg string) error {
	return apierr.BadRequest(msg).WithDetails(map[string]any{"field": field})
}

// normalize 校验并整理一个渠道的字段，生成概要。新建和修改共用；修改时没有填的敏感字段已经用原值补上。
func (c *Channel) normalize() error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 64 {
		return invalid("name", "name must be 1-64 characters")
	}
	if !slices.Contains(Types, c.Type) {
		return invalid("type", "unknown channel type")
	}
	// 只保留这个类型用到的字段，换类型的表单残留不会存进来
	in, sec := c.Config, c.Secret
	c.Config, c.Secret = Config{}, Secret{}
	cfg, s := &c.Config, &c.Secret
	var err error
	switch c.Type {
	case TypeSMTP:
		cfg.Host = strings.TrimSpace(in.Host)
		if cfg.Host == "" || strings.ContainsAny(cfg.Host, "/: ") && !strings.HasPrefix(cfg.Host, "[") {
			return invalid("host", "host must be a host name or IP address without a port")
		}
		cfg.Security = in.Security
		if cfg.Security == "" {
			cfg.Security = SecuritySSL
		}
		if !slices.Contains([]string{SecuritySSL, SecuritySTARTTLS, SecurityNone}, cfg.Security) {
			return invalid("security", "security must be ssl, starttls or none")
		}
		cfg.Port = in.Port
		if cfg.Port == 0 {
			cfg.Port = map[string]int{SecuritySSL: 465, SecuritySTARTTLS: 587, SecurityNone: 25}[cfg.Security]
		}
		if cfg.Port < 1 || cfg.Port > 65535 {
			return invalid("port", "port must be 1-65535")
		}
		cfg.Username = strings.TrimSpace(in.Username)
		s.Password = sec.Password
		if cfg.Username != "" && s.Password == "" {
			return invalid("password", "password is required when a username is set")
		}
		from, err := mail.ParseAddress(strings.TrimSpace(in.From))
		if err != nil {
			return invalid("from", "from must be an email address")
		}
		cfg.From = from.String()
		for _, t := range in.To {
			if t = strings.TrimSpace(t); t == "" {
				continue
			}
			a, err := mail.ParseAddress(t)
			if err != nil {
				return invalid("to", fmt.Sprintf("%q is not an email address", t))
			}
			cfg.To = append(cfg.To, a.Address)
		}
		if len(cfg.To) == 0 || len(cfg.To) > 20 {
			return invalid("to", "1-20 recipients are required")
		}
		cfg.Summary = strings.Join(cfg.To, ", ")
	case TypeWecom, TypeDingtalk, TypeFeishu:
		if s.URL, err = httpURL(sec.URL); err != nil {
			return invalid("url", err.Error())
		}
		s.SignSecret = strings.TrimSpace(sec.SignSecret)
		cfg.Summary = hostOf(s.URL)
	case TypeBark:
		if cfg.Server, err = server(in.Server, DefaultBarkServer); err != nil {
			return invalid("server", err.Error())
		}
		if s.DeviceKey = strings.TrimSpace(sec.DeviceKey); s.DeviceKey == "" || strings.ContainsAny(s.DeviceKey, "/?# ") {
			return invalid("deviceKey", "device key is required")
		}
		cfg.Group = strings.TrimSpace(in.Group)
		cfg.Summary = hostOf(cfg.Server)
	case TypeTelegram:
		if cfg.Server, err = server(in.Server, DefaultTelegramServer); err != nil {
			return invalid("server", err.Error())
		}
		if s.BotToken = strings.TrimSpace(sec.BotToken); s.BotToken == "" || strings.ContainsAny(s.BotToken, "/?# ") {
			return invalid("botToken", "bot token is required")
		}
		if cfg.ChatID = strings.TrimSpace(in.ChatID); cfg.ChatID == "" {
			return invalid("chatId", "chat ID is required")
		}
		cfg.Summary = "chat " + cfg.ChatID
	case TypeNtfy:
		if cfg.Server, err = server(in.Server, DefaultNtfyServer); err != nil {
			return invalid("server", err.Error())
		}
		if s.Topic = strings.TrimSpace(sec.Topic); s.Topic == "" || strings.ContainsAny(s.Topic, "/?# ") {
			return invalid("topic", "topic is required")
		}
		s.Token = strings.TrimSpace(sec.Token)
		cfg.Summary = hostOf(cfg.Server)
	case TypeWebhook:
		if s.URL, err = httpURL(sec.URL); err != nil {
			return invalid("url", err.Error())
		}
		cfg.Method = strings.ToUpper(strings.TrimSpace(in.Method))
		if cfg.Method == "" {
			cfg.Method = http.MethodPost
		}
		if cfg.Method != http.MethodPost && cfg.Method != http.MethodPut {
			return invalid("method", "method must be POST or PUT")
		}
		cfg.ContentType = strings.TrimSpace(in.ContentType)
		if cfg.ContentType == "" {
			cfg.ContentType = "application/json"
		}
		cfg.BodyTemplate = in.BodyTemplate
		if strings.TrimSpace(cfg.BodyTemplate) == "" {
			cfg.BodyTemplate = DefaultBodyTemplate
		}
		if _, err := renderBody(cfg.BodyTemplate, sampleMessage()); err != nil {
			return invalid("bodyTemplate", err.Error())
		}
		for k, v := range sec.Headers {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			if !validHeader(k) || strings.ContainsAny(v, "\r\n") {
				return invalid("headers", fmt.Sprintf("invalid header %q", k))
			}
			if s.Headers == nil {
				s.Headers = map[string]string{}
			}
			s.Headers[http.CanonicalHeaderKey(k)] = v
		}
		cfg.Summary = cfg.Method + " " + hostOf(s.URL)
	}
	return nil
}

// marshal 返回保存到数据库的两段 JSON。
func (c *Channel) marshal() (cfg, secret []byte, err error) {
	if cfg, err = json.Marshal(c.Config); err != nil {
		return nil, nil, err
	}
	secret, err = json.Marshal(c.Secret)
	return cfg, secret, err
}

// Merge 用 update 覆盖 cur：类型不能改；没有填的敏感字段保持原值（docs/03 §12“只写不读”）。
// 请求头作为一个整体：传了就整体替换。
func Merge(cur, update *Channel) (*Channel, error) {
	if update.Type != "" && update.Type != cur.Type {
		return nil, invalid("type", "type cannot be changed")
	}
	out := *update
	out.ID, out.Type, out.CreatedAt = cur.ID, cur.Type, cur.CreatedAt
	keep := func(v *string, old string) {
		if *v == "" {
			*v = old
		}
	}
	s := &out.Secret
	keep(&s.Password, cur.Secret.Password)
	keep(&s.URL, cur.Secret.URL)
	keep(&s.SignSecret, cur.Secret.SignSecret)
	keep(&s.DeviceKey, cur.Secret.DeviceKey)
	keep(&s.BotToken, cur.Secret.BotToken)
	keep(&s.Topic, cur.Secret.Topic)
	keep(&s.Token, cur.Secret.Token)
	if s.Headers == nil {
		s.Headers = cur.Secret.Headers
	}
	return &out, nil
}

func httpURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("url must start with http:// or https:// and have a host")
	}
	if u.User != nil {
		return "", fmt.Errorf("url must not contain a user name or password; use a header instead")
	}
	return raw, nil
}

// server 校验 Bark、ntfy、Telegram 的服务器地址，不填时用默认值。去掉结尾的 /。
func server(raw, def string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return def, nil
	}
	u, err := httpURL(raw)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(u, "/"), nil
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return ""
}

// validHeader 检查请求头名称是 RFC 9110 的 token。
func validHeader(k string) bool {
	for _, r := range k {
		if r > 127 || !(r == '-' || r == '_' || r == '.' || r == '!' || r == '#' || r == '$' || r == '%' || r == '&' || r == '\'' ||
			r == '*' || r == '+' || r == '^' || r == '`' || r == '|' || r == '~' ||
			('0' <= r && r <= '9') || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z')) {
			return false
		}
	}
	return k != ""
}

// renderBody 用消息渲染自定义 Webhook 的请求体模板。模板是 Go 的 text/template，json 函数把值转成 JSON 字符串。
func renderBody(tmpl string, m Message) (string, error) {
	t, err := template.New("body").Option("missingkey=error").Funcs(template.FuncMap{
		"json": func(v any) (string, error) {
			b, err := json.Marshal(v)
			return string(b), err
		},
	}).Parse(tmpl)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := t.Execute(&b, m); err != nil {
		return "", err
	}
	return b.String(), nil
}
