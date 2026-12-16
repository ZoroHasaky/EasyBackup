package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"easybackup/internal/apierr"
	"easybackup/internal/db"
	"easybackup/internal/logging"
	"easybackup/internal/restic"
	"easybackup/internal/secrets"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func code(err error) string {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func field(err error) any {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Details["field"]
	}
	return nil
}

func s3Storage() *Storage {
	return &Storage{Name: "oss", Type: TypeS3, Config: Config{Preset: "aliyun", Endpoint: "oss-cn-hangzhou.aliyuncs.com",
		Region: "oss-cn-hangzhou", Bucket: "nas-backup", AccessKey: "AKIDEXAMPLE"}, Secret: Secret{SecretKey: "wJalrXUtnFEMI-secret"}, BasePath: "/restic/"}
}

func TestNormalize(t *testing.T) {
	st := s3Storage()
	if err := st.normalize(); err != nil {
		t.Fatal(err)
	}
	// 预设决定默认的寻址方式；Endpoint 补上 https://；基础路径去掉首尾的 /
	if st.Config.BucketLookup != "dns" || st.Config.Endpoint != "https://oss-cn-hangzhou.aliyuncs.com" || st.BasePath != "restic" {
		t.Fatalf("%+v", st)
	}
	if got := RepoURL(st, "photos"); got != "s3:https://oss-cn-hangzhou.aliyuncs.com/nas-backup/restic/photos" {
		t.Fatalf("url %q", got)
	}

	dav := &Storage{Name: "坚果云", Type: TypeWebDAV, Config: Config{URL: "https://dav.jianguoyun.com/dav/", User: "me@example.com"}, Secret: Secret{Password: "app-pass"}}
	if err := dav.normalize(); err != nil || dav.Config.Vendor != "other" || dav.Config.URL != "https://dav.jianguoyun.com/dav" {
		t.Fatalf("%+v %v", dav, err)
	}
	if got := RepoURL(dav, "photos"); got != "rclone:eb:photos" {
		t.Fatalf("url %q", got)
	}
	// OpenList 的根目录不能建目录，基础路径必填
	if err := (&Storage{Name: "ol", Type: TypeOpenList, BasePath: " / "}).normalize(); field(err) != "basePath" {
		t.Fatalf("openlist without base path: %v", err)
	}
	ol := &Storage{Name: "ol", Type: TypeOpenList, BasePath: "百度网盘/backup"}
	if err := ol.normalize(); err != nil || ol.Config.URL != "http://openlist:5244/dav" || ol.Config.Vendor != "other" {
		t.Fatalf("openlist %+v %v", ol, err)
	}
	if got := RepoURL(ol, "nas"); got != "rclone:eb:百度网盘/backup/nas" {
		t.Fatalf("url %q", got)
	}
	rc := &Storage{Name: "od", Type: TypeRclone, Secret: Secret{Rclone: "[onedrive]\ntype = onedrive\ntoken = {\"a\":1}\n"}}
	if err := rc.normalize(); err != nil || rc.Config.RcloneType != "onedrive" || rc.Config.RcloneName != "onedrive" || !rc.HasOAuthToken() {
		t.Fatalf("rclone %+v %v", rc, err)
	}

	for name, tc := range map[string]struct {
		mod   func(*Storage)
		field string
	}{
		"empty name":        {func(s *Storage) { s.Name = " " }, "name"},
		"unknown type":      {func(s *Storage) { s.Type = "ftp" }, "type"},
		"endpoint path":     {func(s *Storage) { s.Config.Endpoint = "https://s3.example.com/bucket" }, "endpoint"},
		"endpoint userinfo": {func(s *Storage) { s.Config.Endpoint = "https://u:p@s3.example.com" }, "endpoint"},
		"no bucket":         {func(s *Storage) { s.Config.Bucket = "" }, "bucket"},
		"no secret key":     {func(s *Storage) { s.Secret.SecretKey = "" }, "secretKey"},
		"dotdot base path":  {func(s *Storage) { s.BasePath = "a/../b" }, "basePath"},
		"bad proxy":         {func(s *Storage) { s.Proxy = "proxy:8080" }, "proxy"},
		"bad lookup":        {func(s *Storage) { s.Config.BucketLookup = "virtual" }, "bucketLookup"},
	} {
		st := s3Storage()
		tc.mod(st)
		if err := st.normalize(); field(err) != tc.field {
			t.Errorf("%s: %v (field %v)", name, err, field(err))
		}
	}
	for _, bad := range []string{"ftp://dav.example.com", "https://user:pw@dav.example.com", "dav.example.com"} {
		d := &Storage{Name: "d", Type: TypeWebDAV, Config: Config{URL: bad}}
		if err := d.normalize(); field(err) != "url" {
			t.Errorf("url %q: %v", bad, err)
		}
	}
	w := &Storage{Name: "w", Type: TypeRclone, Secret: Secret{Rclone: "[s]\ntype = crypt\nremote = x:"}}
	if err := w.normalize(); field(err) != "rclone" {
		t.Errorf("crypt accepted: %v", err)
	}
}

type fixture struct {
	svc  *Service
	db   *db.DB
	sec  *logging.Secrets
	path string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "easybackup.db")
	d, err := db.Open(context.Background(), path, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	box, err := secrets.NewBox(bytes.Repeat([]byte{3}, secrets.MasterKeySize))
	if err != nil {
		t.Fatal(err)
	}
	sec := &logging.Secrets{}
	e := Engines{Restic: engine("restic"), Rclone: engine("rclone"), RunDir: filepath.Join(dir, "run"), CacheDir: filepath.Join(dir, "cache")}
	return &fixture{svc: NewService(d, box, sec, e, &restic.Runner{Path: e.Restic}, quiet), db: d, sec: sec, path: path}
}

func TestCRUDAndSecretsAtRest(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	st, err := f.svc.Create(ctx, s3Storage())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, s3Storage()); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	got, err := f.svc.Get(ctx, st.ID)
	if err != nil || got.Secret.SecretKey != "wJalrXUtnFEMI-secret" || got.Config.Bucket != "nas-backup" {
		t.Fatalf("%+v %v", got, err)
	}
	// 修改时不填密钥表示保持原值；类型不能改
	upd := s3Storage()
	upd.Name, upd.Secret.SecretKey = "oss-2", ""
	got, err = f.svc.Update(ctx, st.ID, upd)
	if err != nil || got.Name != "oss-2" || got.Secret.SecretKey != "wJalrXUtnFEMI-secret" {
		t.Fatalf("update %+v %v", got, err)
	}
	upd.Type = TypeWebDAV
	if _, err := f.svc.Update(ctx, st.ID, upd); field(err) != "type" {
		t.Fatalf("type change: %v", err)
	}
	// 数据库文件里搜不到密钥的明文（M1 验收）
	f.db.Close()
	for _, p := range []string{f.path, f.path + "-wal"} {
		b, _ := os.ReadFile(p)
		if bytes.Contains(b, []byte("wJalrXUtnFEMI-secret")) {
			t.Fatalf("secret in plain text in %s", p)
		}
	}
	// 加载过的凭据登记到了日志脱敏
	if got := f.sec.Redact("auth failed for wJalrXUtnFEMI-secret"); strings.Contains(got, "wJalr") {
		t.Fatalf("not registered for redaction: %q", got)
	}
}

func TestDeleteInUse(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	st, _ := f.svc.Create(ctx, s3Storage())
	now := time.Now().UnixMilli()
	if _, err := f.db.Sql().ExecContext(ctx, `INSERT INTO repositories (id, name, storage_id, path, password_enc, created_at, updated_at) VALUES ('r1', 'r1', ?, 'p', x'00', ?, ?)`, st.ID, now, now); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, st.ID); code(err) != "storage_in_use" {
		t.Fatalf("in use: %v", err)
	}
	if _, err := f.db.Sql().ExecContext(ctx, `DELETE FROM repositories`); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, st.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	var e *apierr.Error
	if errors.As(ErrInUse, &e) && e.Status != http.StatusConflict {
		t.Fatal("storage_in_use should be 409")
	}
}

func TestWithToken(t *testing.T) {
	out, err := WithToken("[od]\ntype = onedrive\ntoken = {\"old\":1}\ndrive_id = x\n", `{"new":2}`)
	if err != nil || out != "[od]\ntype = onedrive\ntoken = {\"new\":2}\ndrive_id = x\n" {
		t.Fatalf("%q %v", out, err)
	}
}

// engine 返回 dev/bin 下的 restic 或 rclone，没有时返回空串。
func engine(name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p, _ := filepath.Abs(filepath.Join("..", "..", "..", "dev", "bin", name))
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// 集成测试：连本机的测试端点（bash dev/endpoints.sh start），用真实的 restic 和 rclone（docs/05 §11）。
// 端点或 dev/bin 不在时跳过。
func endpoints(t *testing.T) {
	t.Helper()
	if engine("restic") == "" || engine("rclone") == "" {
		t.Skip("dev/bin not downloaded (bash dev/get-engines.sh)")
	}
	for _, u := range []string{"http://127.0.0.1:19000/", "http://127.0.0.1:19001/"} {
		resp, err := http.Get(u)
		if err != nil {
			t.Skip("test endpoints not running (bash dev/endpoints.sh start)")
		}
		resp.Body.Close()
	}
}

func testS3() *Storage {
	return &Storage{Name: "s3", Type: TypeS3, Config: Config{Preset: "minio", Endpoint: "http://127.0.0.1:19000", Bucket: "eb-test", AccessKey: "eb-test-key"},
		Secret: Secret{SecretKey: "eb-test-secret-123"}}
}

func testDAV() *Storage {
	return &Storage{Name: "dav", Type: TypeWebDAV, Config: Config{URL: "http://127.0.0.1:19001", User: "eb-dav"}, Secret: Secret{Password: "eb-dav-pass-123"}}
}

func TestConnectionAgainstEndpoints(t *testing.T) {
	endpoints(t)
	f := newFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		st   func() *Storage
		ok   bool
		want string
	}{
		{"s3 ok", testS3, true, ""},
		{"s3 wrong secret", func() *Storage { s := testS3(); s.Secret.SecretKey = "wrong"; return s }, false, "Access Denied"},
		{"dav ok", testDAV, true, ""},
		{"dav wrong password", func() *Storage { s := testDAV(); s.Secret.Password = "wrong"; return s }, false, "401 Unauthorized"},
		{"dav wrong address", func() *Storage { s := testDAV(); s.Config.URL = "http://127.0.0.1:19099"; return s }, false, "19099"},
	} {
		st, err := f.svc.Prepare(ctx, tc.st(), "")
		if err != nil {
			t.Fatal(err)
		}
		res := f.svc.Test(ctx, st)
		if res.OK != tc.ok || !strings.Contains(res.Message, tc.want) {
			t.Errorf("%s: %+v", tc.name, res)
		}
	}
	// 临时的 rclone 配置和 HOME 目录用完就删
	entries, _ := os.ReadDir(f.svc.engines.RunDir)
	if len(entries) != 0 {
		t.Errorf("run dir not cleaned: %v", entries)
	}
}

func TestS3UnreachableTimesOut(t *testing.T) {
	endpoints(t)
	if testing.Short() {
		t.Skip("takes 30 seconds")
	}
	f := newFixture(t)
	st := testS3()
	st.Config.Endpoint = "http://127.0.0.1:19099"
	st, err := f.svc.Prepare(context.Background(), st, "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res := f.svc.Test(context.Background(), st)
	if res.OK || !strings.Contains(res.Message, "no response within 30 seconds") || time.Since(start) > 45*time.Second {
		t.Fatalf("%+v after %v", res, time.Since(start))
	}
}
