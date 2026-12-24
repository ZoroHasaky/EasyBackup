// Package httpx 是 HTTP 层的通用中间件：统一错误输出、异常恢复、访问日志、来源 IP、安全响应头、请求体大小限制。
package httpx

import (
	"context"
	"encoding/json"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"easybackup/internal/apierr"
)

type body struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

// WriteError 把错误写成统一的错误体（docs/03 §12）。内部错误的原因写入日志，不返回给客户端。
func WriteError(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	e := apierr.From(err)
	// 只记录意料之外的错误。setup_required（503）等是正常的业务状态，访问日志里已有记录
	if e.Code == apierr.CodeInternal {
		log.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(body{Error: errorBody{Code: e.Code, Message: e.Message, Details: e.Details}})
}

// Recover 捕获 handler 中的 panic，记录调用栈并返回 500。
func Recover(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				if v == http.ErrAbortHandler { //nolint:errorlint // net/http 约定原样比较
					panic(v)
				}
				log.ErrorContext(r.Context(), "panic", "method", r.Method, "path", r.URL.Path, "panic", v, "stack", string(debug.Stack()))
				WriteError(w, r, log, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "internal server error"))
			}()
			next.ServeHTTP(w, r)
		})
	}
}

type ctxKey int

const clientKey ctxKey = iota

type clientInfo struct {
	ip     netip.Addr
	secure bool
}

// ClientIP 返回 RealIP 中间件确定的来源 IP。
func ClientIP(ctx context.Context) netip.Addr {
	c, _ := ctx.Value(clientKey).(clientInfo)
	return c.ip
}

// IsSecure 表示请求经 HTTPS 到达：直接是 TLS 连接，或者受信代理在 X-Forwarded-Proto 中声明了 https。
func IsSecure(ctx context.Context) bool {
	c, _ := ctx.Value(clientKey).(clientInfo)
	return c.secure
}

// RealIP 确定请求的来源 IP：直连地址在受信代理列表中时，才从右往左解析 X-Forwarded-For，
// 取第一个不在列表中的地址（docs/03 §9）。默认列表为空，此时 X-Forwarded-For 一律忽略。
// 同时按同样的规则判断请求是否经 HTTPS 到达。
func RealIP(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip, viaProxy := clientIP(r, trusted)
			secure := r.TLS != nil
			if viaProxy {
				protos := strings.Split(strings.Join(r.Header.Values("X-Forwarded-Proto"), ","), ",")
				secure = strings.EqualFold(strings.TrimSpace(protos[len(protos)-1]), "https")
			}
			ctx := context.WithValue(r.Context(), clientKey, clientInfo{ip: ip, secure: secure})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// clientIP 返回来源 IP，以及直连方是否为受信代理。
func clientIP(r *http.Request, trusted []netip.Prefix) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	ip = ip.Unmap()
	isTrusted := func(a netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	if !isTrusted(ip) {
		return ip, false
	}
	return forwardedFor(r, ip, isTrusted), true
}

// forwardedFor 从右往左解析 X-Forwarded-For，跳过受信代理，返回第一个不受信的地址。
func forwardedFor(r *http.Request, ip netip.Addr, isTrusted func(netip.Addr) bool) netip.Addr {
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		h := strings.TrimSpace(hops[i])
		if h == "" {
			continue
		}
		a, err := netip.ParseAddr(h)
		if err != nil {
			// 格式不对的条目之前的内容都不可信，停在最后一个可信的代理上
			return ip
		}
		a = a.Unmap()
		if !isTrusted(a) {
			return a
		}
		ip = a
	}
	return ip
}

// AccessLog 记录每个请求。成功的请求用 debug 级别，4xx 用 info，5xx 用 warn。
// 只记录路由模板，不记录查询参数和路径中的 ID。
func AccessLog(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}
			level := slog.LevelDebug
			switch {
			case status >= 500:
				level = slog.LevelWarn
			case status >= 400:
				level = slog.LevelInfo
			}
			if !log.Enabled(r.Context(), level) {
				return
			}
			route := r.URL.Path
			if rc := chi.RouteContext(r.Context()); rc != nil && rc.RoutePattern() != "" {
				route = rc.RoutePattern()
			}
			log.Log(r.Context(), level, "http", "method", r.Method, "route", route, "status", status,
				"ms", time.Since(start).Milliseconds(), "bytes", ww.BytesWritten(), "ip", ClientIP(r.Context()))
		})
	}
}

// contentSecurityPolicy 适用于 Web 前端（docs/04 §4）。
//   - style-src 'unsafe-inline'：Naive UI 在运行时插入 <style>；
//   - blob:：恢复凭据等下载用 Blob 地址；
//   - connect-src 'self' 同时覆盖同源的 SSE（/api/v1/events）。
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self'; " +
	"font-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// SecurityHeaders 给所有响应加安全相关的头。Referrer-Policy 用 no-referrer，地址不经 Referer 外泄。
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// LimitBody 限制请求体大小。超出时读取请求体会得到 *http.MaxBytesError，统一错误输出会转换为 413。
func LimitBody(n int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, n)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireJSON 要求修改类请求（POST、PUT、PATCH、DELETE）的 Content-Type 是 application/json，否则返回 415。
// 这是防跨站请求的手段（docs/03 §9）：浏览器跨站提交的表单只能是 form、multipart 或 text/plain，
// 带 application/json 的跨站请求要先过 CORS 预检，而服务端不开放 CORS。没有请求体的 DELETE 也要带这个头。
func RequireJSON(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
			default:
				mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil || mt != "application/json" {
					WriteError(w, r, log, apierr.New(http.StatusUnsupportedMediaType, apierr.CodeUnsupportedMedia,
						"Content-Type must be application/json"))
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
