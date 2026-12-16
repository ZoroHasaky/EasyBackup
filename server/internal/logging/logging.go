// Package logging 提供带凭据脱敏的日志（docs/03 §13）。
//
// 脱敏分两层：按字段名整体隐藏（password、secret、token、key 等），以及把登记过的凭据值从任何文本中替换掉。
// 后者覆盖 restic、rclone 的错误输出这类无法按字段名识别的内容。
package logging

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const mask = "***"

// URL 中的账号密码，例如 https://user:pass@dav.example.com/。
var urlUserinfo = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*)://[^/\s@]+@`)

// 这些字段的值整体隐藏。另外，名称里含 password、secret、token，或者以 _key、Key 结尾的字段也隐藏
// （repoPassword、secretAccessKey、master_key）。
var secretKeys = map[string]bool{
	"password": true, "pass": true, "secret": true, "token": true, "key": true,
	"authorization": true, "cookie": true, "setup_code": true,
}

// 文本中的令牌：查询参数、Authorization / Cookie 头，以及 RESTIC_PASSWORD=… 这类环境变量的写法。
var (
	tokenParam = regexp.MustCompile(`(?i)([?&](?:token|access_token|refresh_token|jwt|key|sign|signature)=)[^&\s"']+`)
	authHeader = regexp.MustCompile(`(?i)\b(authorization|cookie|set-cookie)(["']?\s*[:=]\s*["']?)(?:bearer\s+|basic\s+)?[^\s"',;]+`)
	envSecret  = regexp.MustCompile(`\b([A-Z0-9_]*(?:PASSWORD|SECRET|TOKEN|_KEY)[A-Z0-9_]*=)[^\s"']+`)
	// EasyBackup 自己的 API 令牌（auth.APITokenPrefix），出现在哪里都替换
	apiToken = regexp.MustCompile(`\bebk_[A-Za-z0-9_-]{20,}`)
)

// minSecretLen 以下的值不登记：太短的值会把日志里无关的内容也替换掉。
const minSecretLen = 4

// Secrets 登记加载过的凭据值。零值可用，并发安全。
type Secrets struct {
	mu     sync.RWMutex
	values []string // 按长度从长到短，长的先替换，避免只替换掉一部分
}

// Add 登记凭据值，之后日志中出现这些值时替换为 ***。
func (s *Secrets) Add(values ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range values {
		if len(v) < minSecretLen || slices.Contains(s.values, v) {
			continue
		}
		s.values = append(s.values, v)
	}
	slices.SortFunc(s.values, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
}

// Redact 先替换登记过的凭据值，再按格式脱敏（Redact）。s 为 nil 时只按格式脱敏。
func (s *Secrets) Redact(text string) string {
	if s != nil {
		s.mu.RLock()
		for _, v := range s.values {
			text = strings.ReplaceAll(text, v, mask)
		}
		s.mu.RUnlock()
	}
	return Redact(text)
}

// Redact 把字符串中 URL 携带的账号密码、令牌参数、认证头和敏感的环境变量替换为 ***。
func Redact(s string) string {
	s = urlUserinfo.ReplaceAllString(s, "$1://"+mask+"@")
	s = tokenParam.ReplaceAllString(s, "${1}"+mask)
	s = envSecret.ReplaceAllString(s, "${1}"+mask)
	s = apiToken.ReplaceAllString(s, mask)
	return authHeader.ReplaceAllString(s, "${1}${2}"+mask)
}

func secretKey(k string) bool {
	if strings.HasSuffix(k, "Key") {
		return true
	}
	k = strings.ToLower(k)
	return secretKeys[k] || strings.Contains(k, "password") || strings.Contains(k, "secret") ||
		strings.Contains(k, "token") || strings.HasSuffix(k, "_key")
}

// New 返回输出文本格式日志的 Logger，所有消息和字段都经过脱敏。sec 可以为 nil。
func New(w io.Writer, level slog.Level, sec *Secrets) *slog.Logger {
	return slog.New(redactHandler{slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}), sec})
}

type redactHandler struct {
	inner slog.Handler
	sec   *Secrets
}

func (h redactHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l)
}

func (h redactHandler) Handle(ctx context.Context, r slog.Record) error {
	nr := slog.NewRecord(r.Time, r.Level, h.sec.Redact(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		nr.AddAttrs(h.redactAttr(a))
		return true
	})
	return h.inner.Handle(ctx, nr)
}

func (h redactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		out[i] = h.redactAttr(a)
	}
	return redactHandler{h.inner.WithAttrs(out), h.sec}
}

func (h redactHandler) WithGroup(name string) slog.Handler {
	return redactHandler{h.inner.WithGroup(name), h.sec}
}

func (h redactHandler) redactAttr(a slog.Attr) slog.Attr {
	if secretKey(a.Key) {
		return slog.String(a.Key, mask)
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, h.sec.Redact(v.String()))
	case slog.KindGroup:
		g := v.Group()
		out := make([]slog.Attr, len(g))
		for i, ga := range g {
			out[i] = h.redactAttr(ga)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			return slog.String(a.Key, h.sec.Redact(err.Error()))
		}
		if s, ok := v.Any().([]string); ok {
			out := make([]string, len(s))
			for i, x := range s {
				out[i] = h.sec.Redact(x)
			}
			return slog.Any(a.Key, out)
		}
	}
	return slog.Attr{Key: a.Key, Value: v}
}
