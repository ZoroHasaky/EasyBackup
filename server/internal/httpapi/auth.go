package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/auth"
	"easybackup/internal/db/store"
	"easybackup/internal/httpx"
)

const sessionCookie = "easybackup_session"

// 尚未初始化时可以调用的接口（docs/04 §2.3）。其余的都要求登录。
var publicOperations = map[string]bool{
	"GetSystemInfo":   true,
	"GetSetupStatus":  true,
	"VerifySetupCode": true,
	"Setup":           true,
	"Login":           true,
}

// 尚未初始化时只能调用这些接口。
var setupOperations = map[string]bool{
	"GetSystemInfo":   true,
	"GetSetupStatus":  true,
	"VerifySetupCode": true,
	"Setup":           true,
}

// 只能用会话 Cookie 调用的接口：API 令牌不能管理令牌、改密码和注销（docs/03 §9）。
var sessionOnlyOperations = map[string]bool{
	"ListApiTokens":  true,
	"CreateApiToken": true,
	"DeleteApiToken": true,
	"ChangePassword": true,
	"Logout":         true,
}

var (
	errSetupRequired = apierr.New(http.StatusServiceUnavailable, apierr.CodeSetupRequired, "not set up yet")
	errSessionOnly   = apierr.New(http.StatusForbidden, apierr.CodeForbidden, "this operation requires a login session, not an API token")
)

type ctxKey int

const (
	principalKey ctxKey = iota
	userAgentKey
)

// principal 返回已登录的请求方。只有要求登录的接口才保证不为 nil。
func principal(ctx context.Context) *auth.Principal {
	p, _ := ctx.Value(principalKey).(*auth.Principal)
	return p
}

func userAgent(ctx context.Context) string {
	ua, _ := ctx.Value(userAgentKey).(string)
	return ua
}

// authMiddleware 在每个接口执行前检查初始化状态和登录状态。
// 防跨站请求不用 CSRF 令牌：Cookie 是 SameSite=Strict，修改类请求又必须是 JSON（httpx.RequireJSON，docs/03 §9）。
func (s *Server) authMiddleware(f StrictHandlerFunc, operationID string) StrictHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (any, error) {
		if !s.auth.Initialized() && !setupOperations[operationID] {
			return nil, errSetupRequired
		}
		ctx = context.WithValue(ctx, userAgentKey, r.UserAgent())
		if publicOperations[operationID] {
			return f(ctx, w, r, request)
		}
		p, err := s.authenticate(ctx, w, r)
		if err != nil {
			return nil, err
		}
		if p.TokenID != "" && sessionOnlyOperations[operationID] {
			return nil, errSessionOnly
		}
		return f(context.WithValue(ctx, principalKey, p), w, r, request)
	}
}

// authenticate 校验请求方。带了 Authorization 头时只按 API 令牌认证（Bearer），不看 Cookie；
// 否则从 Cookie 中取会话令牌并校验，无效时顺便清除 Cookie，续期后重新下发 Cookie。
func (s *Server) authenticate(ctx context.Context, w http.ResponseWriter, r *http.Request) (*auth.Principal, error) {
	if h := r.Header.Get("Authorization"); h != "" {
		scheme, token, ok := strings.Cut(h, " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			return nil, auth.ErrUnauthorized
		}
		return s.auth.AuthenticateAPIToken(ctx, strings.TrimSpace(token))
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, auth.ErrUnauthorized
	}
	secure := httpx.IsSecure(ctx)
	p, err := s.auth.Authenticate(ctx, c.Value, httpx.ClientIP(ctx))
	if errors.Is(err, auth.ErrUnauthorized) {
		clearSessionCookie(w, secure)
	}
	if err != nil {
		return nil, err
	}
	if p.Renewed != nil {
		setSessionCookie(w, *p.Renewed, secure)
	}
	return p, nil
}

// setSessionCookie 写入会话 Cookie：HttpOnly、SameSite=Strict，经 HTTPS 访问时加 Secure（docs/03 §9）。
func setSessionCookie(w http.ResponseWriter, sess auth.Session, secure bool) {
	// #nosec G124 -- Secure 按是否经 HTTPS 访问设置：局域网里常用 http 访问，加了 Secure 浏览器就不保存 Cookie
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: sess.Token, Path: "/", MaxAge: int(time.Until(sess.Expires).Seconds()),
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode,
	})
}

func clearSessionCookie(w http.ResponseWriter, secure bool) {
	// #nosec G124 -- 同 setSessionCookie
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) VerifySetupCode(_ context.Context, req VerifySetupCodeRequestObject) (VerifySetupCodeResponseObject, error) {
	if err := s.auth.CheckSetupCode(req.Body.SetupCode); err != nil {
		return nil, err
	}
	return VerifySetupCode204Response{}, nil
}

func (s *Server) Setup(ctx context.Context, req SetupRequestObject) (SetupResponseObject, error) {
	b := req.Body
	user, err := s.auth.Setup(ctx, auth.SetupRequest{
		Code: b.SetupCode, Username: b.Username, Password: b.Password, InstanceName: deref(b.InstanceName),
	})
	if err != nil {
		return nil, err
	}
	// 完成后直接登录（docs/04 §2.11）
	sess, err := s.auth.CreateSession(ctx, user.ID, false, userAgent(ctx), httpx.ClientIP(ctx))
	if err != nil {
		return nil, err
	}
	return setupResponse{sess: sess, secure: httpx.IsSecure(ctx), body: Setup200JSONResponse(toUser(user))}, nil
}

func (s *Server) Login(ctx context.Context, req LoginRequestObject) (LoginResponseObject, error) {
	b := req.Body
	user, sess, err := s.auth.Login(ctx, auth.LoginRequest{
		Username: b.Username, Password: b.Password, Remember: deref(b.RememberMe),
		UserAgent: userAgent(ctx), IP: httpx.ClientIP(ctx),
	})
	if err != nil {
		return nil, err
	}
	return loginResponse{sess: sess, secure: httpx.IsSecure(ctx), body: Login200JSONResponse(toUser(user))}, nil
}

func (s *Server) Logout(ctx context.Context, _ LogoutRequestObject) (LogoutResponseObject, error) {
	if err := s.auth.Logout(ctx, principal(ctx)); err != nil {
		return nil, err
	}
	return logoutResponse{secure: httpx.IsSecure(ctx)}, nil
}

func (s *Server) GetMe(ctx context.Context, _ GetMeRequestObject) (GetMeResponseObject, error) {
	return GetMe200JSONResponse(toUser(principal(ctx).User)), nil
}

func (s *Server) ChangePassword(ctx context.Context, req ChangePasswordRequestObject) (ChangePasswordResponseObject, error) {
	err := s.auth.ChangePassword(ctx, principal(ctx), req.Body.CurrentPassword, req.Body.NewPassword, httpx.ClientIP(ctx))
	if err != nil {
		return nil, err
	}
	return ChangePassword204Response{}, nil
}

func toUser(u store.User) User {
	id, _ := uuid.Parse(u.ID)
	return User{Id: id, Username: u.Username}
}

// setupResponse、loginResponse 在 JSON 响应之外写入会话 Cookie。生成的响应类型没有设置 Cookie 的字段。
type setupResponse struct {
	sess   auth.Session
	secure bool
	body   Setup200JSONResponse
}

func (r setupResponse) VisitSetupResponse(w http.ResponseWriter) error {
	setSessionCookie(w, r.sess, r.secure)
	return r.body.VisitSetupResponse(w)
}

type loginResponse struct {
	sess   auth.Session
	secure bool
	body   Login200JSONResponse
}

func (r loginResponse) VisitLoginResponse(w http.ResponseWriter) error {
	setSessionCookie(w, r.sess, r.secure)
	return r.body.VisitLoginResponse(w)
}

type logoutResponse struct{ secure bool }

func (r logoutResponse) VisitLogoutResponse(w http.ResponseWriter) error {
	clearSessionCookie(w, r.secure)
	return Logout204Response{}.VisitLogoutResponse(w)
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
