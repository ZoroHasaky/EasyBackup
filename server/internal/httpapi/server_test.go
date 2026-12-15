package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/auth"
	"easybackup/internal/db"
	"easybackup/internal/engine"
	"easybackup/internal/events"
	"easybackup/internal/logging"
	"easybackup/internal/notify"
	"easybackup/internal/plan"
	"easybackup/internal/repository"
	"easybackup/internal/restic"
	"easybackup/internal/scheduler"
	"easybackup/internal/secrets"
	"easybackup/internal/storage"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const password = "kitchen-window-42"

type testServer struct {
	s      *Server
	engine *engine.Engine
	h      http.Handler
	code   string
	cookie *http.Cookie
}

func newTestServer(t *testing.T, trusted ...netip.Prefix) *testServer {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(dir, "easybackup.db"), quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	sec, err := secrets.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := auth.NewService(d, sec, quiet)
	code, err := a.Init(ctx)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "sources")
	if err := os.MkdirAll(filepath.Join(src, "photos"), 0o755); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.NewBox(bytes.Repeat([]byte{5}, secrets.MasterKeySize))
	if err != nil {
		t.Fatal(err)
	}
	engines := storage.Engines{RunDir: filepath.Join(dir, "run"), CacheDir: filepath.Join(dir, "cache")}
	st := storage.NewService(d, box, &logging.Secrets{}, engines, &restic.Runner{}, quiet)
	broker := events.New()
	eng := engine.New(d, broker, &logging.Secrets{}, quiet, engine.Options{LogDir: filepath.Join(dir, "logs", "runs")})
	engCtx, stopEngine := context.WithCancel(ctx)
	if err := eng.Start(engCtx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopEngine(); eng.Wait() })
	repos := repository.NewService(d, box, &logging.Secrets{}, st, eng, broker, quiet)
	sched := scheduler.New(time.UTC, quiet)
	plans := plan.NewService(d, repos, eng, sched, broker, quiet, src)
	nt := notify.NewService(d, box, &logging.Secrets{}, quiet)
	s := NewServer(Deps{DB: d, Auth: a, Storages: st, Repos: repos, Plans: plans, Notify: nt, Engine: eng, Events: broker, Log: quiet, SourceRoot: src, RestoreRoot: dir, Timezone: "Asia/Shanghai",
		DataDir: dir, CacheDir: filepath.Join(dir, "cache"), KeySource: "generated"})
	return &testServer{s: s, engine: eng, h: NewRouter(s, trusted), code: code}
}

func (ts *testServer) do(method, path, contentType, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	if ts.cookie != nil {
		r.AddCookie(ts.cookie)
	}
	rec := httptest.NewRecorder()
	ts.h.ServeHTTP(rec, r)
	return rec
}

func (ts *testServer) json(method, path string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	return ts.do(method, path, "application/json", string(b))
}

// setup 完成初始化，之后的请求带上会话 Cookie。
func (ts *testServer) setup(t *testing.T) {
	t.Helper()
	rec := ts.json(http.MethodPost, "/api/v1/setup", map[string]any{"setupCode": ts.code, "username": "admin", "password": password})
	if rec.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body)
	}
	ts.cookie = sessionFrom(t, rec)
}

func sessionFrom(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatalf("no session cookie in %v", rec.Header())
	return nil
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("not an error body: %s", rec.Body)
	}
	return e.Error.Code
}

func TestHealthz(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.do(http.MethodGet, "/healthz", "", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Fatalf("%d %q", rec.Code, rec.Body)
	}
}

func TestSystemInfo(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.do(http.MethodGet, "/api/v1/system/info", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var info SystemInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.Name != auth.DefaultInstanceName || info.ApiVersion != APIVersion || info.Version == "" || !info.SetupRequired {
		t.Fatalf("%+v", info)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("headers %v", rec.Header())
	}
}

func TestErrors(t *testing.T) {
	ts := newTestServer(t)
	for _, tc := range []struct {
		method, path, ct string
		status           int
		code             string
	}{
		{http.MethodGet, "/api/v1/nope", "", http.StatusNotFound, "not_found"},
		{http.MethodPost, "/api/v1/system/info", "application/json", http.StatusMethodNotAllowed, "method_not_allowed"},
		{http.MethodPost, "/api/v1/system/info", "text/plain", http.StatusUnsupportedMediaType, "unsupported_media_type"},
		{http.MethodGet, "/api/v1/me", "", http.StatusServiceUnavailable, "setup_required"},
		{http.MethodPost, "/api/v1/setup", "application/json", http.StatusBadRequest, "bad_request"},
	} {
		rec := ts.do(tc.method, tc.path, tc.ct, "{bad json")
		if rec.Code != tc.status || errorCode(t, rec) != tc.code {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body)
		}
	}
}

func TestWebUIFallback(t *testing.T) {
	ts := newTestServer(t)
	// 前端路由由 webui 处理；接口路径下的未知地址不能落到 index.html
	if rec := ts.do(http.MethodGet, "/overview", "", ""); rec.Code == http.StatusOK &&
		strings.Contains(rec.Header().Get("Content-Type"), "json") {
		t.Fatalf("frontend route served as JSON: %s", rec.Body)
	}
}

func TestSetupFlow(t *testing.T) {
	ts := newTestServer(t)

	rec := ts.do(http.MethodGet, "/api/v1/setup/status", "", "")
	var st SetupStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.SetupRequired || *st.Timezone != "Asia/Shanghai" || len(*st.Sources) != 1 || (*st.Sources)[0].Name != "photos" ||
		!*st.RestoreWritable || *st.CodeLocked {
		t.Fatalf("setup status: %s", rec.Body)
	}

	if rec := ts.json(http.MethodPost, "/api/v1/setup/verify-code", map[string]any{"setupCode": "wrong"}); errorCode(t, rec) != "setup_code_invalid" {
		t.Fatalf("wrong code: %s", rec.Body)
	}
	if rec := ts.json(http.MethodPost, "/api/v1/setup/verify-code", map[string]any{"setupCode": strings.ToLower(ts.code)}); rec.Code != http.StatusNoContent {
		t.Fatalf("verify code: %d %s", rec.Code, rec.Body)
	}
	// 修改类请求必须是 JSON
	if rec := ts.do(http.MethodPost, "/api/v1/setup", "text/plain", `{}`); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain setup: %d", rec.Code)
	}

	ts.setup(t)
	c := ts.cookie
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Secure || c.Path != "/" || c.MaxAge <= 0 {
		t.Fatalf("cookie attributes: %+v", c)
	}
	rec = ts.do(http.MethodGet, "/api/v1/me", "", "")
	var me User
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil || rec.Code != http.StatusOK || me.Username != "admin" {
		t.Fatalf("me after setup: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.json(http.MethodPost, "/api/v1/setup", map[string]any{"setupCode": ts.code, "username": "x", "password": password}); errorCode(t, rec) != "already_setup" {
		t.Fatalf("second setup: %s", rec.Body)
	}
	// 初始化之后不再透露目录信息
	if rec := ts.do(http.MethodGet, "/api/v1/setup/status", "", ""); strings.Contains(rec.Body.String(), "sources") {
		t.Fatalf("setup status after setup: %s", rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/system/info", "", ""); !strings.Contains(rec.Body.String(), `"setupRequired":false`) {
		t.Fatalf("system info after setup: %s", rec.Body)
	}
}

func TestLoginLogout(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	ts.cookie = nil

	if rec := ts.do(http.MethodGet, "/api/v1/me", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me without cookie: %d", rec.Code)
	}
	if rec := ts.json(http.MethodPost, "/api/v1/auth/login", map[string]any{"username": "admin", "password": "wrong-one-1"}); errorCode(t, rec) != "invalid_credentials" {
		t.Fatalf("wrong password: %s", rec.Body)
	}
	rec := ts.json(http.MethodPost, "/api/v1/auth/login", map[string]any{"username": "Admin", "password": password, "rememberMe": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	ts.cookie = sessionFrom(t, rec)
	if ts.cookie.MaxAge < 29*24*3600 {
		t.Fatalf("remember me max age %d", ts.cookie.MaxAge)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/me", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("me: %d", rec.Code)
	}

	if rec := ts.json(http.MethodPut, "/api/v1/me/password", map[string]any{"currentPassword": "nope-nope-1", "newPassword": "new-garden-path-7"}); errorCode(t, rec) != "wrong_password" {
		t.Fatalf("wrong current password: %s", rec.Body)
	}
	if rec := ts.json(http.MethodPut, "/api/v1/me/password", map[string]any{"currentPassword": password, "newPassword": "new-garden-path-7"}); rec.Code != http.StatusNoContent {
		t.Fatalf("change password: %d %s", rec.Code, rec.Body)
	}

	rec = ts.do(http.MethodPost, "/api/v1/auth/logout", "application/json", "")
	if rec.Code != http.StatusNoContent || sessionFrom(t, rec).MaxAge >= 0 {
		t.Fatalf("logout: %d %v", rec.Code, rec.Header())
	}
	if rec := ts.do(http.MethodGet, "/api/v1/me", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout: %d", rec.Code)
	}
	// 无效的 Cookie 被清除
	ts.cookie = &http.Cookie{Name: sessionCookie, Value: "bogus"}
	rec = ts.do(http.MethodGet, "/api/v1/me", "", "")
	if rec.Code != http.StatusUnauthorized || sessionFrom(t, rec).MaxAge >= 0 {
		t.Fatalf("bogus cookie: %d %v", rec.Code, rec.Header())
	}
}

func TestSecureCookieBehindHTTPSProxy(t *testing.T) {
	ts := newTestServer(t, netip.MustParsePrefix("192.0.2.1/32"))
	b, _ := json.Marshal(map[string]any{"setupCode": ts.code, "username": "admin", "password": password})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/setup", strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	ts.h.ServeHTTP(rec, r)
	if c := sessionFrom(t, rec); !c.Secure {
		t.Fatalf("cookie should be Secure behind an HTTPS proxy: %+v", c)
	}
}

func TestStoragesAPI(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	in := map[string]any{"name": "oss", "type": "s3", "secretKey": "wJalrXUtnFEMI-secret", "basePath": "restic",
		"s3": map[string]any{"preset": "aliyun", "endpoint": "oss-cn-hangzhou.aliyuncs.com", "region": "oss-cn-hangzhou", "bucket": "nas", "accessKey": "AKID"}}
	rec := ts.json(http.MethodPost, "/api/v1/storages", in)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	// 敏感字段只写不读
	if strings.Contains(rec.Body.String(), "wJalrXUtnFEMI") {
		t.Fatalf("secret in response: %s", rec.Body)
	}
	var st Storage
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.SecretSet || *st.S3.BucketLookup != "dns" || *st.S3.Endpoint != "https://oss-cn-hangzhou.aliyuncs.com" || st.Summary != "oss-cn-hangzhou.aliyuncs.com / nas" {
		t.Fatalf("%+v", st)
	}
	if rec := ts.json(http.MethodPost, "/api/v1/storages", in); errorCode(t, rec) != "storage_name_taken" || rec.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d %s", rec.Code, rec.Body)
	}
	bad := map[string]any{"name": "x", "type": "s3", "s3": map[string]any{"endpoint": "e.example.com/path", "bucket": "b", "accessKey": "a"}, "secretKey": "s"}
	rec = ts.json(http.MethodPost, "/api/v1/storages", bad)
	var e ErrorResponse
	json.Unmarshal(rec.Body.Bytes(), &e)
	if rec.Code != http.StatusBadRequest || e.Error.Details == nil || (*e.Error.Details)["field"] != "endpoint" {
		t.Fatalf("bad endpoint: %d %s", rec.Code, rec.Body)
	}

	// 修改时不传密钥表示保持原值
	in["name"] = "oss-2"
	delete(in, "secretKey")
	rec = ts.json(http.MethodPut, "/api/v1/storages/"+st.Id.String(), in)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"secretSet":true`) || !strings.Contains(rec.Body.String(), `"oss-2"`) {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	rec = ts.do(http.MethodGet, "/api/v1/storages", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"repositories":0`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodDelete, "/api/v1/storages/"+st.Id.String(), "application/json", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/storages/"+st.Id.String(), "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted: %d", rec.Code)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/storages/not-a-uuid", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", rec.Code)
	}
	// 未登录不能访问
	ts.cookie = nil
	if rec := ts.do(http.MethodGet, "/api/v1/storages", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
}

func TestRunsAPIAndEvents(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	srv := httptest.NewServer(ts.h)
	defer srv.Close()

	// SSE：带上会话 Cookie 订阅
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/events", nil)
	req.AddCookie(ts.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %d %v", resp.StatusCode, resp.Header)
	}
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()

	id, err := ts.engine.Enqueue(context.Background(), engine.Job{Kind: engine.KindSelftest, Trigger: engine.TriggerManual,
		Op: func(_ context.Context, r *engine.Run) engine.Result {
			r.Logf("step one")
			return engine.Result{Summary: map[string]any{"steps": 3}}
		}})
	if err != nil {
		t.Fatal(err)
	}
	// 收到这个运行结束的 run.updated
	timeout := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatal("stream closed")
			}
			if strings.HasPrefix(l, "data: ") && strings.Contains(l, id) && strings.Contains(l, `"status":"success"`) {
				done = true
			}
		case <-timeout:
			t.Fatal("no run.updated with status success")
		}
	}

	rec := ts.do(http.MethodGet, "/api/v1/runs/"+id, "", "")
	var run Run
	if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil || run.Status != "success" || run.Summary["steps"] != float64(3) {
		t.Fatalf("get run: %d %s", rec.Code, rec.Body)
	}
	rec = ts.do(http.MethodGet, "/api/v1/runs?kind=selftest", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), id) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	rec = ts.do(http.MethodGet, "/api/v1/runs/"+id+"/log", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "step one") || rec.Header().Get("X-Log-Size") == "" {
		t.Fatalf("log: %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	size := rec.Header().Get("X-Log-Size")
	if rec := ts.do(http.MethodGet, "/api/v1/runs/"+id+"/log?offset="+size, "", ""); rec.Body.Len() != 0 {
		t.Fatalf("log from end: %q", rec.Body)
	}
	if rec := ts.do(http.MethodPost, "/api/v1/runs/"+id+"/cancel", "application/json", ""); rec.Code != http.StatusConflict {
		t.Fatalf("cancel finished run: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/runs/"+uuid.NewString(), "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown run: %d", rec.Code)
	}

	// 未登录不能订阅
	anon, _ := http.Get(srv.URL + "/api/v1/events")
	anon.Body.Close()
	if anon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous events: %d", anon.StatusCode)
	}
}

func TestRepositoriesAPI(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	rec := ts.do(http.MethodGet, "/api/v1/repositories/password", "", "")
	if rec.Code != http.StatusOK || len(rec.Body.String()) < 40 {
		t.Fatalf("password: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/repositories", "", ""); rec.Code != http.StatusOK || rec.Body.String() != "[]\n" {
		t.Fatalf("list: %d %q", rec.Code, rec.Body)
	}
	// 存储不存在
	rec = ts.json(http.MethodPost, "/api/v1/repositories/probe", map[string]any{"storageId": uuid.NewString(), "path": "p", "password": "12345678"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("probe unknown storage: %d %s", rec.Code, rec.Body)
	}
	// 导出恢复凭据要先输对管理员密码
	rec = ts.json(http.MethodPost, "/api/v1/repositories/"+uuid.NewString()+"/recovery-kit", map[string]any{"password": "wrong-pass-1"})
	if errorCode(t, rec) != "wrong_password" {
		t.Fatalf("kit with wrong password: %d %s", rec.Code, rec.Body)
	}
	rec = ts.json(http.MethodPost, "/api/v1/repositories/"+uuid.NewString()+"/recovery-kit", map[string]any{"password": password})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("kit for unknown repository: %d %s", rec.Code, rec.Body)
	}
}

func TestPlansAPI(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	// 目录浏览：只列出目录；不能走出根目录
	rec := ts.do(http.MethodGet, "/api/v1/fs?root=sources", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"photos"`) {
		t.Fatalf("fs: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/fs?root=sources&path=../..", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("fs escape: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/fs?root=etc", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("fs bad root: %d", rec.Code)
	}
	// cron 预览按服务端的时区
	rec = ts.do(http.MethodGet, "/api/v1/schedule/preview?cron=0+2+*+*+*&count=2", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `T02:00:00+08:00`) || !strings.Contains(rec.Body.String(), `"timezone":"Asia/Shanghai"`) {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/schedule/preview?cron=bad", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("preview bad: %d", rec.Code)
	}
	// 新建任务要有存在的仓库
	rec = ts.json(http.MethodPost, "/api/v1/plans", map[string]any{"name": "照片", "sources": []string{"photos"}, "targets": []string{"6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"targets"`) {
		t.Fatalf("plan without repository: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/plans", "", ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodPost, "/api/v1/plans/6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20/run", "application/json", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("run missing: %d", rec.Code)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/repositories/6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20/snapshots", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("snapshots of a missing repository: %d", rec.Code)
	}
	if rec := ts.do(http.MethodPost, "/api/v1/repositories/6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20/snapshots/abc/pin", "application/json", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad snapshot id: %d", rec.Code)
	}
}

func TestNotifyAPI(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	var got []map[string]any
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		got = append(got, m)
	}))
	defer hook.Close()
	in := map[string]any{"name": "hook", "type": "webhook", "secret": map[string]any{"url": hook.URL + "/x?token=secret-in-url"}}
	// 发送测试：不保存
	rec := ts.json(http.MethodPost, "/api/v1/notify/channels/test", in)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) || len(got) != 1 || got[0]["event"] != "test" {
		t.Fatalf("test input: %d %s %v", rec.Code, rec.Body, got)
	}
	rec = ts.json(http.MethodPost, "/api/v1/notify/channels", in)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var c NotifyChannel
	json.Unmarshal(rec.Body.Bytes(), &c)
	// 地址只写不读：响应里没有地址，只有“已设置”
	if strings.Contains(rec.Body.String(), "secret-in-url") || len(c.SecretSet) != 1 || c.SecretSet[0] != "url" || !c.Enabled ||
		c.Summary != "POST "+strings.TrimPrefix(hook.URL, "http://") {
		t.Fatalf("create body %s", rec.Body)
	}
	if rec := ts.json(http.MethodPost, "/api/v1/notify/channels", in); errorCode(t, rec) != "channel_name_taken" {
		t.Fatalf("duplicate: %s", rec.Body)
	}
	if rec := ts.json(http.MethodPost, "/api/v1/notify/channels", map[string]any{"name": "x", "type": "bark"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid: %s", rec.Body)
	}
	base := "/api/v1/notify/channels/" + c.Id.String()
	// 修改：不传地址时保持原值，测试仍然发到原地址
	rec = ts.json(http.MethodPut, base, map[string]any{"name": "hook2", "type": "webhook", "config": map[string]any{"method": "PUT"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"method":"PUT"`) {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.json(http.MethodPost, base+"/test", nil); !strings.Contains(rec.Body.String(), `"ok":true`) || len(got) != 2 {
		t.Fatalf("test saved: %s", rec.Body)
	}
	if rec := ts.json(http.MethodPut, base+"/enabled", map[string]any{"enabled": false}); !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("disable: %s", rec.Body)
	}
	// 系统设置：维护通知的渠道要存在；并发上限立即生效
	rec = ts.do(http.MethodGet, "/api/v1/settings", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"logRetentionDays":30`) || !strings.Contains(rec.Body.String(), `"maintenanceChannels":[]`) {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
	}
	set := map[string]any{"instanceName": "家里的 NAS", "concurrency": 3, "logRetentionDays": 7, "maintenanceChannels": []string{c.Id.String()}}
	if rec := ts.json(http.MethodPut, "/api/v1/settings", set); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), c.Id.String()) ||
		ts.engine.Concurrency() != 3 {
		t.Fatalf("put settings: %d %s", rec.Code, rec.Body)
	}
	set["maintenanceChannels"] = []string{"6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20"}
	if rec := ts.json(http.MethodPut, "/api/v1/settings", set); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "maintenanceChannels") {
		t.Fatalf("missing channel: %d %s", rec.Code, rec.Body)
	}
	set["maintenanceChannels"], set["concurrency"] = []string{}, 9
	if rec := ts.json(http.MethodPut, "/api/v1/settings", set); rec.Code != http.StatusBadRequest {
		t.Fatalf("concurrency 9: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/system/info", "", ""); !strings.Contains(rec.Body.String(), "家里的 NAS") {
		t.Fatalf("instance name: %s", rec.Body)
	}
	if rec := ts.json(http.MethodDelete, base, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec := ts.json(http.MethodGet, base, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted: %d", rec.Code)
	}
}

func TestSystemStatus(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	rec := ts.do(http.MethodGet, "/api/v1/system/status", "", "")
	var st SystemStatus
	json.Unmarshal(rec.Body.Bytes(), &st)
	if rec.Code != http.StatusOK || st.Timezone != "Asia/Shanghai" || st.MasterKeySource != "generated" || len(st.Sources) != 1 ||
		st.Sources[0].Name != "photos" || !st.Data.Complete || st.Data.Size == 0 || !st.RestoreWritable {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}
}

func TestOverviewAPI(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	rec := ts.do(http.MethodGet, "/api/v1/overview", "", "")
	want := `{"active":[],"alerts":[],"last24h":{"failed":0,"success":0,"warning":0},"plans":{"enabled":0,"total":0},"repositories":0,"totalSize":0}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("overview: %d %s", rec.Code, rec.Body)
	}
	// 一条失败、一条成功的运行，一条在排队
	ctx := context.Background()
	done := make(chan struct{})
	for _, fail := range []bool{true, false} {
		id, err := ts.engine.Enqueue(ctx, engine.Job{Kind: engine.KindSelftest, Trigger: engine.TriggerManual, Op: func(context.Context, *engine.Run) engine.Result {
			if fail {
				return engine.Result{Err: errors.New("boom")}
			}
			return engine.Result{}
		}})
		if err != nil {
			t.Fatal(err)
		}
		for range 200 {
			if r, _ := ts.engine.Get(ctx, id); r.FinishedAt != nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if _, err := ts.engine.Enqueue(ctx, engine.Job{Kind: engine.KindSelftest, Trigger: engine.TriggerManual, Op: func(context.Context, *engine.Run) engine.Result {
		<-done
		return engine.Result{}
	}}); err != nil {
		t.Fatal(err)
	}
	defer close(done)
	rec = ts.do(http.MethodGet, "/api/v1/overview", "", "")
	var o Overview
	json.Unmarshal(rec.Body.Bytes(), &o)
	if o.Last24h.Failed != 1 || o.Last24h.Success != 1 || len(o.Active) != 1 || o.Active[0].Kind != "selftest" {
		t.Fatalf("overview: %s", rec.Body)
	}
}
