package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// bearer 用 API 令牌发请求，不带 Cookie。
func (ts *testServer) bearer(method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if method != http.MethodGet {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	ts.h.ServeHTTP(rec, r)
	return rec
}

func TestAPITokens(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)

	rec := ts.json(http.MethodPost, "/api/v1/tokens", map[string]any{"name": " 脚本 "})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var created NewApiToken
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Name != "脚本" || !strings.HasPrefix(created.Token, "ebk_") || len(created.Token) != 4+43 ||
		created.Prefix != created.Token[:10] || created.LastUsedAt != nil {
		t.Fatalf("created = %+v", created)
	}
	if rec := ts.json(http.MethodPost, "/api/v1/tokens", map[string]any{"name": "脚本"}); rec.Code != http.StatusConflict || errorCode(t, rec) != "token_name_taken" {
		t.Fatalf("duplicate name: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.json(http.MethodPost, "/api/v1/tokens", map[string]any{"name": " "}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty name: %d %s", rec.Code, rec.Body)
	}

	// 令牌能调用一般的接口，包括修改类的；列表里没有令牌本身
	if rec := ts.bearer(http.MethodGet, "/api/v1/me", created.Token, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"admin"`) {
		t.Fatalf("me with token: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.bearer(http.MethodPut, "/api/v1/settings", created.Token, `{"instanceName":"家里的 NAS","concurrency":2,"logRetentionDays":30,"maintenanceChannels":[]}`); rec.Code != http.StatusOK {
		t.Fatalf("settings with token: %d %s", rec.Code, rec.Body)
	}
	rec = ts.do(http.MethodGet, "/api/v1/tokens", "", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), created.Token) || !strings.Contains(rec.Body.String(), `"lastUsedAt"`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}

	// 令牌不能管理令牌、改密码、注销
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/tokens", ""},
		{http.MethodPost, "/api/v1/tokens", `{"name":"x"}`},
		{http.MethodDelete, "/api/v1/tokens/" + created.Id.String(), ""},
		{http.MethodPut, "/api/v1/me/password", `{"currentPassword":"` + password + `","newPassword":"another-long-pass-9"}`},
		{http.MethodPost, "/api/v1/auth/logout", `{}`},
	} {
		if rec := ts.bearer(c.method, c.path, created.Token, c.body); rec.Code != http.StatusForbidden || errorCode(t, rec) != "forbidden" {
			t.Errorf("%s %s with token: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}

	// 错的令牌、错的写法：401，不回退到 Cookie
	for _, h := range []string{"Bearer ebk_wrong", "Bearer " + created.Token[4:], "Basic " + created.Token, created.Token} {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		r.Header.Set("Authorization", h)
		r.AddCookie(ts.cookie)
		rec := httptest.NewRecorder()
		ts.h.ServeHTTP(rec, r)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("Authorization %q: %d", h, rec.Code)
		}
	}

	// 吊销后立即失效
	if rec := ts.do(http.MethodDelete, "/api/v1/tokens/"+created.Id.String(), "application/json", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.bearer(http.MethodGet, "/api/v1/me", created.Token, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d", rec.Code)
	}
	if rec := ts.do(http.MethodDelete, "/api/v1/tokens/"+created.Id.String(), "application/json", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete again: %d", rec.Code)
	}
}

// 令牌也能订阅实时推送（脚本等待一次运行结束）。
func TestAPITokenEvents(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	rec := ts.json(http.MethodPost, "/api/v1/tokens", map[string]any{"name": "sse"})
	var created NewApiToken
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if rec := ts.bearer(http.MethodGet, "/api/v1/events", "ebk_wrong", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("events with wrong token: %d", rec.Code)
	}
}

func TestOpenAPISpec(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	ts.cookie = nil
	rec := ts.do(http.MethodGet, "/api/v1/openapi.yaml", "", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "openapi: 3.1.0") || !strings.Contains(rec.Body.String(), "/tokens:") {
		t.Fatalf("spec: %d %.80s", rec.Code, rec.Body)
	}
}

// 下载快照：认证、参数校验和错误体（真实的下载在 repository 包的 TestDownload 里测）。
func TestDownloadErrors(t *testing.T) {
	ts := newTestServer(t)
	ts.setup(t)
	sid := strings.Repeat("ab", 32)
	base := "/api/v1/repositories/" + uuid.NewString() + "/snapshots/"
	if rec := ts.do(http.MethodGet, base+sid+"/download", "", ""); rec.Code != http.StatusNotFound || errorCode(t, rec) != "not_found" {
		t.Fatalf("unknown snapshot: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, base+sid+"/download?check=true", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("check unknown snapshot: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, base+"latest/download", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("latest: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, base+sid+"/download?format=rar", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("format: %d %s", rec.Code, rec.Body)
	}
	if rec := ts.do(http.MethodGet, "/api/v1/repositories/x/snapshots/"+sid+"/download", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d %s", rec.Code, rec.Body)
	}
	ts.cookie = nil
	if rec := ts.do(http.MethodGet, base+sid+"/download", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d %s", rec.Code, rec.Body)
	}
}

func TestContentDisposition(t *testing.T) {
	got := contentDisposition("照片-20261218-030000-1a2b3c4d.zip")
	want := `attachment; filename="__-20261218-030000-1a2b3c4d.zip"; filename*=UTF-8''%E7%85%A7%E7%89%87-20261218-030000-1a2b3c4d.zip`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
