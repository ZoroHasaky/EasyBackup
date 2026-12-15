package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"easybackup/internal/apierr"
	"easybackup/internal/db"
	"easybackup/internal/secrets"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const goodPassword = "kitchen-window-42"

// clock 是可以手动拨动的时钟
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type fixture struct {
	svc    *Service
	db     *db.DB
	sec    *secrets.Store
	clock  *clock
	delays []time.Duration
	code   string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(context.Background(), filepath.Join(dir, "easybackup.db"), quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	sec, err := secrets.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{db: d, sec: sec, clock: &clock{t: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}}
	f.svc = newService(d, sec, quiet, f.clock.Now)
	f.svc.sleep = func(_ context.Context, d time.Duration) { f.delays = append(f.delays, d) }
	f.code, err = f.svc.Init(context.Background())
	if err != nil || f.code == "" {
		t.Fatalf("init: code %q err %v", f.code, err)
	}
	return f
}

func (f *fixture) setup(t *testing.T) {
	t.Helper()
	if _, err := f.svc.Setup(context.Background(), SetupRequest{Code: f.code, Username: " Admin ", Password: goodPassword}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) login(t *testing.T, remember bool) Session {
	t.Helper()
	_, sess, err := f.svc.Login(context.Background(), LoginRequest{Username: "admin", Password: goodPassword, Remember: remember, IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func code(err error) string {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

var ip = netip.MustParseAddr("192.168.1.20")

func TestCheckPassword(t *testing.T) {
	for pw, want := range map[string]string{
		"short":                   WeakTooShort,
		"password":                WeakCommon,
		"PassWord1":               WeakCommon, // 比对时不区分大小写
		"qwertyuiop":              WeakCommon,
		"admin123!":               "",
		"administrator":           WeakAsUsername,
		goodPassword:              "",
		"密码密码密码密码":                "", // 8 个字符，按字符计数而不是字节
		string(make([]byte, 129)): WeakTooLong,
	} {
		err := CheckPassword(pw, "administrator")
		var w *WeakPasswordError
		got := ""
		if errors.As(err, &w) {
			got = w.Reason
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", pw, got, want)
		}
	}
}

func TestHashAndVerify(t *testing.T) {
	h := NewHasher()
	ctx := context.Background()
	hash, err := h.Hash(ctx, goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	// 参数按 docs/03 §9
	if want := "$argon2id$v=19$m=65536,t=3,p=4$"; hash[:len(want)] != want {
		t.Fatalf("hash %q, want prefix %q", hash, want)
	}
	if ok, err := h.Verify(ctx, goodPassword, hash); err != nil || !ok {
		t.Fatalf("verify: %v %v", ok, err)
	}
	if ok, _ := h.Verify(ctx, goodPassword+"x", hash); ok {
		t.Fatal("wrong password verified")
	}
	if _, err := h.Verify(ctx, goodPassword, "$argon2id$v=19$m=999999999,t=2,p=1$AAAA$AAAA"); err == nil {
		t.Fatal("absurd parameters should be rejected")
	}
	if h2, _ := h.Hash(ctx, goodPassword); h2 == hash {
		t.Fatal("salt must be random")
	}
}

// 同时发出的大量尝试：结果出来之前，进行中的尝试也计入锁定上限。
func TestLimiterConcurrentAttempts(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	l := newLoginLimiter(c.Now)
	started := 0
	for range 50 {
		if l.begin("k") == 0 {
			started++
		}
	}
	if started != lockFailures {
		t.Fatalf("%d attempts started concurrently, want %d", started, lockFailures)
	}
	for range started {
		l.fail("k")
	}
	if l.begin("k") != lockDuration {
		t.Fatal("should be locked after the in-flight attempts failed")
	}
	// 出错放弃的尝试不计入
	l2 := newLoginLimiter(c.Now)
	for range 20 {
		if l2.begin("k") != 0 {
			t.Fatal("cancelled attempts must not count")
		}
		l2.cancel("k")
	}
}

func TestLimiter(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	l := newLoginLimiter(c.Now)
	var delays []time.Duration
	for i := 1; i <= 9; i++ {
		d, locked := l.fail("k")
		if locked {
			t.Fatalf("locked after %d failures", i)
		}
		delays = append(delays, d)
	}
	want := []time.Duration{0, 0, 0, 0, 0, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	for i := range want {
		if delays[i] != want[i] {
			t.Fatalf("delays %v, want %v", delays, want)
		}
	}
	if _, locked := l.fail("k"); !locked || l.locked("k") != lockDuration {
		t.Fatalf("10th failure should lock for %v", lockDuration)
	}
	if l.locked("other") != 0 {
		t.Fatal("other keys are not affected")
	}
	c.Add(lockDuration)
	if l.locked("k") != 0 {
		t.Fatal("lock should expire")
	}

	// 失败分散在 15 分钟窗口之外时不锁定
	l2 := newLoginLimiter(c.Now)
	for i := 0; i < 20; i++ {
		if _, locked := l2.fail("k"); locked {
			t.Fatalf("locked at %d although failures are spread out", i)
		}
		c.Add(2 * time.Minute)
	}
	l2.succeed("k")
	if d, _ := l2.fail("k"); d != 0 {
		t.Fatal("success should reset the streak")
	}
	c.Add(failureWindow)
	l2.prune()
	if len(l2.entries) != 0 {
		t.Fatal("prune should drop stale entries")
	}
}

func TestSetup(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if f.svc.Initialized() {
		t.Fatal("fresh instance should not be initialized")
	}
	if got, _ := f.sec.SetupCode(); got != f.code {
		t.Fatalf("setup code file %q, want %q", got, f.code)
	}
	req := SetupRequest{Code: f.code, Username: "admin", Password: goodPassword}

	for _, tc := range []struct {
		name string
		mod  func(*SetupRequest)
		code string
	}{
		{"bad username", func(r *SetupRequest) { r.Username = "a" }, "invalid_username"},
		{"weak password", func(r *SetupRequest) { r.Password = "iloveyou" }, "weak_password"},
		{"password same as username", func(r *SetupRequest) { r.Username, r.Password = "backupadmin", "BackupAdmin" }, "weak_password"},
		{"long instance name", func(r *SetupRequest) { r.InstanceName = "123456789012345678901234567890123" }, "bad_request"},
	} {
		r := req
		tc.mod(&r)
		if _, err := f.svc.Setup(ctx, r); code(err) != tc.code {
			t.Errorf("%s: err %v, want %s", tc.name, err, tc.code)
		}
	}

	if err := f.svc.CheckSetupCode("wrong"); code(err) != "setup_code_invalid" {
		t.Fatalf("wrong code: %v", err)
	}
	// 用户输入的初始化码可以是小写、带分隔符
	r := req
	r.Code = f.code[:4] + "-" + f.code[4:]
	if err := f.svc.CheckSetupCode(r.Code); err != nil {
		t.Fatalf("check code: %v", err)
	}
	r.InstanceName = "  家里的 NAS "
	u, err := f.svc.Setup(ctx, r)
	if err != nil || u.Username != "admin" || u.ID == "" {
		t.Fatalf("setup: %+v %v", u, err)
	}
	if !f.svc.Initialized() {
		t.Fatal("should be initialized")
	}
	if _, err := f.sec.SetupCode(); err == nil {
		t.Fatal("setup code file should be removed")
	}
	var name string
	if err := f.db.GetSetting(ctx, SettingInstanceName, &name); err != nil || name != "家里的 NAS" {
		t.Fatalf("instance name %q (err %v)", name, err)
	}
	if _, err := f.svc.Setup(ctx, req); !errors.Is(err, ErrAlreadySetup) {
		t.Fatalf("second setup: %v", err)
	}
	if err := f.svc.CheckSetupCode(f.code); !errors.Is(err, ErrAlreadySetup) {
		t.Fatalf("check code after setup: %v", err)
	}

	// 重启后仍是已初始化状态，不再生成初始化码
	svc2 := newService(f.db, f.sec, quiet, f.clock.Now)
	if c, err := svc2.Init(ctx); err != nil || c != "" || !svc2.Initialized() {
		t.Fatalf("restart: code %q err %v", c, err)
	}
}

func TestSetupCodeLocksAfterTenFailures(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	bad := SetupRequest{Code: "ZZZZZZZZ", Username: "admin", Password: goodPassword}
	for i := 1; i < maxSetupFailures; i++ {
		_, err := f.svc.Setup(ctx, bad)
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != "setup_code_invalid" || e.Details["remainingAttempts"] != maxSetupFailures-i {
			t.Fatalf("attempt %d: %v %v", i, err, e)
		}
	}
	if _, err := f.svc.Setup(ctx, bad); !errors.Is(err, ErrSetupCodeLocked) {
		t.Fatalf("10th failure: %v", err)
	}
	good := bad
	good.Code = f.code
	if _, err := f.svc.Setup(ctx, good); !errors.Is(err, ErrSetupCodeLocked) || !f.svc.SetupLocked() {
		t.Fatalf("correct code after lock must still fail: %v", err)
	}
	// 重启生成新码后可以继续
	newCode, err := f.svc.Init(ctx)
	if err != nil || newCode == f.code {
		t.Fatalf("new code %q (err %v)", newCode, err)
	}
	good.Code = newCode
	if _, err := f.svc.Setup(ctx, good); err != nil {
		t.Fatal(err)
	}
}

func TestLoginAndSessions(t *testing.T) {
	f := newFixture(t)
	f.setup(t)
	ctx := context.Background()

	u, sess, err := f.svc.Login(ctx, LoginRequest{Username: "ADMIN", Password: goodPassword, IP: ip, UserAgent: "Edge"})
	if err != nil || u.Username != "admin" {
		t.Fatalf("login: %+v %v", u, err)
	}
	if got := sess.Expires.Sub(f.clock.Now()); got != sessionTTL {
		t.Fatalf("session ttl %v", got)
	}
	p, err := f.svc.Authenticate(ctx, sess.Token, ip)
	if err != nil || p.User.Username != "admin" || p.Renewed != nil {
		t.Fatalf("authenticate: %+v %v", p, err)
	}

	// 滑动续期：6 天后访问一次，再过 6 天仍然有效
	f.clock.Add(6 * 24 * time.Hour)
	p, err = f.svc.Authenticate(ctx, sess.Token, ip)
	if err != nil || p.Renewed == nil || p.Renewed.Expires.Sub(f.clock.Now()) != sessionTTL {
		t.Fatalf("renew: %+v %v", p, err)
	}
	f.clock.Add(6 * 24 * time.Hour)
	if _, err := f.svc.Authenticate(ctx, sess.Token, ip); err != nil {
		t.Fatalf("after sliding renewal: %v", err)
	}
	// 7 天不访问就过期
	f.clock.Add(sessionTTL + time.Second)
	if _, err := f.svc.Authenticate(ctx, sess.Token, ip); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired session: %v", err)
	}

	sess = f.login(t, true)
	if sess.Expires.Sub(f.clock.Now()) != rememberTTL {
		t.Fatalf("remember me: %v", sess.Expires)
	}
	p, _ = f.svc.Authenticate(ctx, sess.Token, ip)
	if err := f.svc.Logout(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Authenticate(ctx, sess.Token, ip); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("after logout: %v", err)
	}
	if _, err := f.svc.Authenticate(ctx, "", ip); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("empty token: %v", err)
	}
}

func TestLoginFailuresAreRateLimited(t *testing.T) {
	f := newFixture(t)
	f.setup(t)
	ctx := context.Background()
	wrong := LoginRequest{Username: "admin", Password: "not-the-password", IP: ip}
	for i := 1; i < lockFailures; i++ {
		if _, _, err := f.svc.Login(ctx, wrong); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if len(f.delays) != lockFailures-1-freeFailures {
		t.Fatalf("delays %v", f.delays)
	}
	if _, _, err := f.svc.Login(ctx, wrong); code(err) != apierr.CodeRateLimited {
		t.Fatalf("10th failure: %v", err)
	}
	// 锁定期间密码正确也不行，但换一个 IP 不受影响
	right := wrong
	right.Password = goodPassword
	if _, _, err := f.svc.Login(ctx, right); code(err) != apierr.CodeRateLimited {
		t.Fatalf("locked: %v", err)
	}
	right.IP = netip.MustParseAddr("192.168.1.21")
	if _, _, err := f.svc.Login(ctx, right); err != nil {
		t.Fatalf("other ip: %v", err)
	}
	// 不存在的用户返回同样的错误
	if _, _, err := f.svc.Login(ctx, LoginRequest{Username: "nobody", Password: goodPassword, IP: ip}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("unknown user: %v", err)
	}
	var e *apierr.Error
	if errors.As(ErrInvalidCredentials, &e) && e.Status != http.StatusUnauthorized {
		t.Fatal("invalid_credentials should be 401")
	}
}

func TestChangePassword(t *testing.T) {
	f := newFixture(t)
	f.setup(t)
	ctx := context.Background()
	current, other := f.login(t, false), f.login(t, false)
	p, _ := f.svc.Authenticate(ctx, current.Token, ip)

	if err := f.svc.ChangePassword(ctx, p, "wrong-password", "new-garden-path-7", ip); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong current password: %v", err)
	}
	if err := f.svc.ChangePassword(ctx, p, goodPassword, "password", ip); code(err) != "weak_password" {
		t.Fatalf("weak new password: %v", err)
	}
	if err := f.svc.ChangePassword(ctx, p, goodPassword, "new-garden-path-7", ip); err != nil {
		t.Fatal(err)
	}
	// 当前会话保留，其他会话注销
	if _, err := f.svc.Authenticate(ctx, current.Token, ip); err != nil {
		t.Fatalf("current session: %v", err)
	}
	if _, err := f.svc.Authenticate(ctx, other.Token, ip); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("other session: %v", err)
	}
	if _, _, err := f.svc.Login(ctx, LoginRequest{Username: "admin", Password: "new-garden-path-7", IP: ip}); err != nil {
		t.Fatalf("login with new password: %v", err)
	}
}

func TestResetPasswordRevokesSessions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.ResetPassword(ctx, "new-garden-path-7"); err == nil {
		t.Fatal("reset before setup should fail")
	}
	f.setup(t)
	sess := f.login(t, true)
	var weak *WeakPasswordError
	if _, err := f.svc.ResetPassword(ctx, "12345678"); !errors.As(err, &weak) {
		t.Fatalf("weak password: %v", err)
	}
	name, err := f.svc.ResetPassword(ctx, "new-garden-path-7")
	if err != nil || name != "admin" {
		t.Fatalf("reset: %q %v", name, err)
	}
	if _, err := f.svc.Authenticate(ctx, sess.Token, ip); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("session should be revoked: %v", err)
	}
	if _, _, err := f.svc.Login(ctx, LoginRequest{Username: "admin", Password: goodPassword, IP: ip}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("old password should no longer work")
	}
}
