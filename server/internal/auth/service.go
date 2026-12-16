package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/db"
	"easybackup/internal/db/store"
	"easybackup/internal/secrets"
)

// 设置项
const (
	SettingInstanceName = "instance.name"
	SettingSetupAt      = "setup.completed_at"

	DefaultInstanceName = "EasyBackup"
)

// 会话有效期（docs/03 §9）
const (
	sessionTTL  = 7 * 24 * time.Hour
	rememberTTL = 30 * 24 * time.Hour
	// 最后活跃时间最多每 5 分钟写一次数据库
	touchInterval = 5 * time.Minute

	maxSetupFailures = 10
)

// 业务错误码，见 api/openapi.yaml 的 ErrorBody
var (
	ErrAlreadySetup       = apierr.New(http.StatusConflict, "already_setup", "already set up")
	ErrSetupCodeInvalid   = apierr.New(http.StatusBadRequest, "setup_code_invalid", "invalid setup code")
	ErrSetupCodeLocked    = apierr.New(http.StatusForbidden, "setup_code_locked", "too many wrong setup codes; restart the container to get a new one")
	ErrInvalidCredentials = apierr.New(http.StatusUnauthorized, "invalid_credentials", "wrong username or password")
	ErrWrongPassword      = apierr.New(http.StatusBadRequest, "wrong_password", "current password is wrong")
	ErrInvalidUsername    = apierr.New(http.StatusBadRequest, "invalid_username", "username must be 3-32 characters: a-z, 0-9, '.', '_' or '-'")
	ErrUnauthorized       = apierr.New(http.StatusUnauthorized, apierr.CodeUnauthorized, "not logged in or session expired")
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

// NormalizeUsername 返回小写、去掉首尾空白的用户名。不合法时返回 ErrInvalidUsername。
func NormalizeUsername(s string) (string, error) {
	u := strings.ToLower(strings.TrimSpace(s))
	if !usernamePattern.MatchString(u) {
		return "", ErrInvalidUsername
	}
	return u, nil
}

type Service struct {
	db      *db.DB
	q       *store.Queries
	hasher  *Hasher
	limiter *loginLimiter
	secrets *secrets.Store
	log     *slog.Logger
	now     func() time.Time
	sleep   func(ctx context.Context, d time.Duration)

	initialized atomic.Bool

	setupMu       sync.Mutex
	setupCode     string
	setupFailures int
}

// NewService 创建认证服务。sec 只在初始化流程中使用，命令行的 reset-password 可以传 nil。
func NewService(d *db.DB, sec *secrets.Store, log *slog.Logger) *Service {
	return newService(d, sec, log, time.Now)
}

func newService(d *db.DB, sec *secrets.Store, log *slog.Logger, now func() time.Time) *Service {
	return &Service{db: d, q: d.Queries(), hasher: NewHasher(), limiter: newLoginLimiter(now), secrets: sec, log: log, now: now, sleep: sleepCtx}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// Init 判断是否已初始化。尚未初始化时生成新的初始化码并返回，由调用方打印到标准输出（docs/03 §9）。
func (s *Service) Init(ctx context.Context) (setupCode string, err error) {
	n, err := s.q.CountUsers(ctx)
	if err != nil {
		return "", err
	}
	if n > 0 {
		s.initialized.Store(true)
		return "", s.secrets.RemoveSetupCode()
	}
	code, err := s.secrets.NewSetupCode()
	if err != nil {
		return "", err
	}
	s.setupMu.Lock()
	s.setupCode, s.setupFailures = code, 0
	s.setupMu.Unlock()
	return code, nil
}

func (s *Service) Initialized() bool { return s.initialized.Load() }

// SetupLocked 表示初始化码已因输错太多次作废。
func (s *Service) SetupLocked() bool {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.setupFailures >= maxSetupFailures
}

// CheckSetupCode 只校验初始化码，供初始化向导的第一步使用。输错同样计入次数。
func (s *Service) CheckSetupCode(code string) error {
	if s.initialized.Load() {
		return ErrAlreadySetup
	}
	return s.checkSetupCode(code)
}

type SetupRequest struct {
	Code         string
	Username     string
	Password     string
	InstanceName string
}

// Setup 校验初始化码，创建管理员，保存实例名（docs/04 §2.11）。
func (s *Service) Setup(ctx context.Context, req SetupRequest) (store.User, error) {
	if s.initialized.Load() {
		return store.User{}, ErrAlreadySetup
	}
	if err := s.checkSetupCode(req.Code); err != nil {
		return store.User{}, err
	}
	username, err := NormalizeUsername(req.Username)
	if err != nil {
		return store.User{}, err
	}
	name, err := CleanInstanceName(req.InstanceName)
	if err != nil {
		return store.User{}, err
	}
	if err := CheckPassword(req.Password, username); err != nil {
		return store.User{}, weakPassword(err)
	}
	hash, err := s.hasher.Hash(ctx, req.Password)
	if err != nil {
		return store.User{}, err
	}

	now := s.now()
	ms := now.UnixMilli()
	user := store.User{ID: uuid.NewString(), Username: username, PasswordHash: hash, PasswordChangedAt: ms, CreatedAt: ms, UpdatedAt: ms}
	err = s.db.Tx(ctx, func(q *store.Queries) error {
		n, err := q.CountUsers(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrAlreadySetup
		}
		if err := q.CreateUser(ctx, store.CreateUserParams{
			ID: user.ID, Username: username, PasswordHash: hash, PasswordChangedAt: ms, CreatedAt: ms, UpdatedAt: ms,
		}); err != nil {
			return err
		}
		for k, v := range map[string]any{SettingInstanceName: name, SettingSetupAt: ms} {
			if err := db.PutSettingWith(ctx, q, now, k, v); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return store.User{}, err
	}
	s.initialized.Store(true)
	s.setupMu.Lock()
	s.setupCode = ""
	s.setupMu.Unlock()
	if err := s.secrets.RemoveSetupCode(); err != nil {
		s.log.Warn("remove setup code file", "err", err)
	}
	s.log.Info("set up", "admin", username)
	return user, nil
}

func (s *Service) checkSetupCode(code string) error {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.setupFailures >= maxSetupFailures || s.setupCode == "" {
		return ErrSetupCodeLocked
	}
	// 用户可能输入小写或带分隔符的形式
	given := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
	if subtle.ConstantTimeCompare([]byte(given), []byte(s.setupCode)) == 1 {
		return nil
	}
	s.setupFailures++
	left := maxSetupFailures - s.setupFailures
	s.log.Warn("wrong setup code", "remaining", left)
	if left <= 0 {
		return ErrSetupCodeLocked
	}
	return ErrSetupCodeInvalid.WithDetails(map[string]any{"remainingAttempts": left})
}

// CleanInstanceName 去掉首尾空白，空值用默认名称；最多 32 个字符，不能有控制字符。
func CleanInstanceName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultInstanceName, nil
	}
	if utf8.RuneCountInString(s) > 32 || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", apierr.BadRequest("instanceName must be at most 32 characters").WithDetails(map[string]any{"field": "instanceName"})
	}
	return s, nil
}

func weakPassword(err error) error {
	var w *WeakPasswordError
	if errors.As(err, &w) {
		return apierr.New(http.StatusBadRequest, "weak_password", "password is too weak").WithDetails(map[string]any{"reason": w.Reason})
	}
	return err
}

type LoginRequest struct {
	Username  string
	Password  string
	Remember  bool
	UserAgent string
	IP        netip.Addr
}

// Session 是新建或续期后的会话令牌，写入 Cookie。
type Session struct {
	Token   string
	Expires time.Time
}

// Login 校验用户名密码并创建会话。失败时限速（docs/03 §9）。
func (s *Service) Login(ctx context.Context, req LoginRequest) (store.User, Session, error) {
	username := strings.ToLower(strings.TrimSpace(req.Username))
	key := req.IP.String() + "|" + username
	if d := s.limiter.begin(key); d > 0 {
		return store.User{}, Session{}, rateLimited(d)
	}

	user, err := s.q.GetUserByUsername(ctx, username)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.limiter.cancel(key)
		return store.User{}, Session{}, err
	}
	hash := dummyHash()
	if found {
		hash = user.PasswordHash
	}
	ok, err := s.hasher.Verify(ctx, req.Password, hash)
	if err != nil {
		s.limiter.cancel(key)
		return store.User{}, Session{}, err
	}
	if !ok || !found {
		delay, lockedNow := s.limiter.fail(key)
		if lockedNow {
			s.log.Warn("login locked", "username", username, "ip", req.IP, "minutes", int(lockDuration.Minutes()))
		}
		if delay > 0 {
			s.sleep(ctx, delay)
		}
		if lockedNow {
			return store.User{}, Session{}, rateLimited(lockDuration)
		}
		return store.User{}, Session{}, ErrInvalidCredentials
	}
	s.limiter.succeed(key)

	sess, err := s.CreateSession(ctx, user.ID, req.Remember, req.UserAgent, req.IP)
	if err != nil {
		return store.User{}, Session{}, err
	}
	s.log.Info("login", "username", username, "ip", req.IP)
	return user, sess, nil
}

func rateLimited(retryAfter time.Duration) error {
	secs := int(retryAfter.Round(time.Second).Seconds())
	return apierr.New(http.StatusTooManyRequests, apierr.CodeRateLimited, "too many failed attempts").
		WithDetails(map[string]any{"retryAfterSeconds": max(secs, 1)})
}

// CreateSession 为用户新建会话。初始化完成后自动登录也用它。
func (s *Service) CreateSession(ctx context.Context, userID string, remember bool, userAgent string, ip netip.Addr) (Session, error) {
	now := s.now()
	token, hash := newToken()
	ttl, rem := sessionTTL, int64(0)
	if remember {
		ttl, rem = rememberTTL, 1
	}
	if r := []rune(userAgent); len(r) > 256 {
		userAgent = string(r[:256])
	}
	sess := Session{Token: token, Expires: now.Add(ttl)}
	err := s.q.CreateSession(ctx, store.CreateSessionParams{
		ID: uuid.NewString(), UserID: userID, TokenHash: hash, Remember: rem, UserAgent: userAgent,
		Ip: ip.String(), CreatedAt: now.UnixMilli(), LastSeenAt: now.UnixMilli(), ExpiresAt: sess.Expires.UnixMilli(),
	})
	return sess, err
}

// Principal 是已登录的请求方：用会话 Cookie 登录的（Session 有值），或者用 API 令牌的（TokenID 有值）。
type Principal struct {
	User    store.User
	Session store.Session
	TokenID string
	// Renewed 不为空时，会话已续期，需要重新下发 Cookie
	Renewed *Session
}

// Authenticate 校验会话令牌，返回请求方；令牌无效或过期时返回 ErrUnauthorized。
// 有活动就续期：最多每 5 分钟写一次数据库，同时把有效期往后推。
func (s *Service) Authenticate(ctx context.Context, token string, ip netip.Addr) (*Principal, error) {
	if token == "" {
		return nil, ErrUnauthorized
	}
	now := s.now()
	row, err := s.q.GetSessionByToken(ctx, store.GetSessionByTokenParams{TokenHash: hashToken(token), Now: now.UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	p := &Principal{User: row.User, Session: row.Session}
	if now.Sub(time.UnixMilli(row.Session.LastSeenAt)) >= touchInterval || row.Session.Ip != ip.String() {
		ttl := sessionTTL
		if row.Session.Remember == 1 {
			ttl = rememberTTL
		}
		expires := now.Add(ttl)
		p.Renewed = &Session{Token: token, Expires: expires}
		if err := s.q.TouchSession(ctx, store.TouchSessionParams{
			LastSeenAt: now.UnixMilli(), Ip: ip.String(), ExpiresAt: expires.UnixMilli(), ID: row.Session.ID,
		}); err != nil {
			s.log.Warn("touch session", "err", err)
		}
	}
	return p, nil
}

// VerifyPassword 校验当前登录用户的密码，供“重新验证”使用（导出恢复凭据前，docs/03 §9）。
// 输错同样计入登录限速。
func (s *Service) VerifyPassword(ctx context.Context, p *Principal, password string, ip netip.Addr) error {
	key := ip.String() + "|" + p.User.Username
	if d := s.limiter.begin(key); d > 0 {
		return rateLimited(d)
	}
	ok, err := s.hasher.Verify(ctx, password, p.User.PasswordHash)
	if err != nil {
		s.limiter.cancel(key)
		return err
	}
	if !ok {
		if _, lockedNow := s.limiter.fail(key); lockedNow {
			return rateLimited(lockDuration)
		}
		return ErrWrongPassword
	}
	s.limiter.succeed(key)
	return nil
}

// ChangePassword 校验原密码后修改密码，并注销其他会话，当前会话保留。
func (s *Service) ChangePassword(ctx context.Context, p *Principal, current, next string, ip netip.Addr) error {
	if err := s.VerifyPassword(ctx, p, current, ip); err != nil {
		return err
	}
	if err := CheckPassword(next, p.User.Username); err != nil {
		return weakPassword(err)
	}
	hash, err := s.hasher.Hash(ctx, next)
	if err != nil {
		return err
	}
	now := s.now().UnixMilli()
	return s.db.Tx(ctx, func(q *store.Queries) error {
		if err := q.UpdatePassword(ctx, store.UpdatePasswordParams{PasswordHash: hash, PasswordChangedAt: now, UpdatedAt: now, ID: p.User.ID}); err != nil {
			return err
		}
		return q.DeleteOtherSessions(ctx, store.DeleteOtherSessionsParams{UserID: p.User.ID, ID: p.Session.ID})
	})
}

// Logout 注销会话。
func (s *Service) Logout(ctx context.Context, p *Principal) error {
	return s.q.DeleteSession(ctx, p.Session.ID)
}

// ResetPassword 修改管理员的密码并注销全部会话（`easybackup reset-password`，docs/03 §9）。
// 首版只有一个管理员，返回其用户名。
func (s *Service) ResetPassword(ctx context.Context, password string) (string, error) {
	u, err := s.q.GetOnlyUser(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("not set up yet: open the web page and finish the setup wizard first")
	}
	if err != nil {
		return "", err
	}
	if err := CheckPassword(password, u.Username); err != nil {
		return "", err
	}
	hash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return "", err
	}
	now := s.now().UnixMilli()
	err = s.db.Tx(ctx, func(q *store.Queries) error {
		if err := q.UpdatePassword(ctx, store.UpdatePasswordParams{PasswordHash: hash, PasswordChangedAt: now, UpdatedAt: now, ID: u.ID}); err != nil {
			return err
		}
		return q.DeleteUserSessions(ctx, u.ID)
	})
	if err != nil {
		return "", fmt.Errorf("reset password: %w", err)
	}
	return u.Username, nil
}

// RunCleanup 定期删除过期会话和限速记录，直到 ctx 结束。
func (s *Service) RunCleanup(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if n, err := s.q.DeleteExpiredSessions(ctx, s.now().UnixMilli()); err != nil {
			if ctx.Err() == nil {
				s.log.Warn("delete expired sessions", "err", err)
			}
		} else if n > 0 {
			s.log.Debug("deleted expired sessions", "count", n)
		}
		s.limiter.prune()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
