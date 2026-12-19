package repository

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"easybackup/internal/apierr"
	"easybackup/internal/db"
	"easybackup/internal/engine"
	"easybackup/internal/events"
	"easybackup/internal/logging"
	"easybackup/internal/restic"
	"easybackup/internal/secrets"
	"easybackup/internal/storage"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func code(err error) string {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func bin(name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p, _ := filepath.Abs(filepath.Join("..", "..", "..", "dev", "bin", name))
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

type fixture struct {
	svc      *Service
	storages *storage.Service
	engine   *engine.Engine
	db       *db.DB
	dbPath   string
	logDir   string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "easybackup.db")
	d, err := db.Open(context.Background(), path, quiet)
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secrets.NewBox(bytes.Repeat([]byte{9}, secrets.MasterKeySize))
	sec := &logging.Secrets{}
	e := storage.Engines{Restic: bin("restic"), Rclone: bin("rclone"), RunDir: filepath.Join(dir, "run"), CacheDir: filepath.Join(dir, "cache")}
	st := storage.NewService(d, box, sec, e, &restic.Runner{Path: e.Restic}, quiet)
	ev := events.New()
	logDir := filepath.Join(dir, "logs", "runs")
	eng := engine.New(d, ev, sec, quiet, engine.Options{LogDir: logDir})
	ctx, cancel := context.WithCancel(context.Background())
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); eng.Wait(); d.Close() })
	svc := NewService(d, box, sec, st, eng, ev, quiet)
	svc.ResticVersion, svc.RcloneVersion = "restic 0.20.0", "rclone v1.76.1"
	return &fixture{svc: svc, storages: st, engine: eng, db: d, dbPath: path, logDir: logDir}
}

func TestGeneratePassword(t *testing.T) {
	a, b := GeneratePassword(), GeneratePassword()
	if len(a) != 32 || a == b || strings.ContainsAny(a, "0OIl1") {
		t.Fatalf("%q %q", a, b)
	}
}

func TestKitText(t *testing.T) {
	st := &storage.Storage{Type: storage.TypeS3, Config: storage.Config{Endpoint: "https://oss-cn-hangzhou.aliyuncs.com", Region: "oss-cn-hangzhou",
		Bucket: "nas", AccessKey: "AKID", BucketLookup: "dns"}, Secret: storage.Secret{SecretKey: "wJalr-secret"}}
	text := Kit{InstanceName: "家里的 NAS", RepoName: "oss-main", RepoURL: "s3:https://oss-cn-hangzhou.aliyuncs.com/nas/photos", Password: "pw-1234567890",
		Storage: st, ResticVersion: "restic 0.20.0", GeneratedAt: "2026-12-15"}.Text()
	for _, want := range []string{"pw-1234567890", "wJalr-secret", "AKID", "export RESTIC_REPOSITORY='s3:https://oss-cn-hangzhou.aliyuncs.com/nas/photos'",
		"restic -o s3.bucket-lookup=dns -o s3.region=oss-cn-hangzhou snapshots", "restore latest"} {
		if !strings.Contains(text, want) {
			t.Errorf("kit is missing %q", want)
		}
	}
}

// 集成测试：连本机的测试端点（bash dev/endpoints.sh start），用真实的 restic 和 rclone。
func endpoints(t *testing.T) {
	t.Helper()
	if bin("restic") == "" || bin("rclone") == "" {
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

func waitRun(t *testing.T, e *engine.Engine, id string) *engine.Record {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		r, err := e.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != engine.StatusQueued && r.Status != engine.StatusRunning {
			return r
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("run did not finish")
	return nil
}

func TestRepositoryLifecycle(t *testing.T) {
	endpoints(t)
	ctx := context.Background()
	unique := time.Now().Format("150405.000")
	for _, tc := range []struct {
		name string
		st   *storage.Storage
	}{
		{"s3", &storage.Storage{Name: "s3", Type: storage.TypeS3, Config: storage.Config{Preset: "minio", Endpoint: "http://127.0.0.1:19000",
			Bucket: "eb-test", AccessKey: "eb-test-key"}, Secret: storage.Secret{SecretKey: "eb-test-secret-123"}, BasePath: "it"}},
		{"webdav", &storage.Storage{Name: "dav", Type: storage.TypeWebDAV, Config: storage.Config{URL: "http://127.0.0.1:19001", User: "eb-dav"},
			Secret: storage.Secret{Password: "eb-dav-pass-123"}, BasePath: "it"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			st, err := f.storages.Create(ctx, tc.st)
			if err != nil {
				t.Fatal(err)
			}
			path := "repo-" + strings.ReplaceAll(unique, ".", "-")
			pw := GeneratePassword()

			// 检查：还没有仓库
			p, err := f.svc.Probe(ctx, st.ID, path, pw)
			if err != nil || p.State != ProbeEmpty {
				t.Fatalf("probe empty: %+v %v", p, err)
			}
			// 新建：初始化
			r, created, err := f.svc.Create(ctx, CreateRequest{Name: "repo", StorageID: st.ID, Path: path, Password: pw})
			if err != nil || !created || len(r.ResticID) != 64 {
				t.Fatalf("create: %+v %v %v", r, created, err)
			}
			if _, _, err := f.svc.Create(ctx, CreateRequest{Name: "repo", StorageID: st.ID, Path: path + "x", Password: pw}); !errors.Is(err, ErrNameTaken) {
				t.Fatalf("duplicate name: %v", err)
			}
			if _, _, err := f.svc.Create(ctx, CreateRequest{Name: "other", StorageID: st.ID, Path: path, Password: pw}); !errors.Is(err, ErrPathTaken) {
				t.Fatalf("duplicate path: %v", err)
			}

			// 自检：放进队列，备份、恢复比对、删除
			runID, err := f.svc.StartSelftest(ctx, r.ID, engine.TriggerManual)
			if err != nil {
				t.Fatal(err)
			}
			rec := waitRun(t, f.engine, runID)
			if rec.Status != engine.StatusSuccess {
				log, _ := os.ReadFile(filepath.Join(f.logDir, runID+".log"))
				t.Fatalf("selftest %s: %s\n%s", rec.Status, rec.Error, log)
			}
			if !strings.Contains(string(rec.Summary), `"name":"restore","ok":true`) {
				t.Fatalf("summary %s", rec.Summary)
			}

			// 检查：已有仓库；密码不对
			if p, _ := f.svc.Probe(ctx, st.ID, path, pw); p.State != ProbeExisting {
				t.Fatalf("probe existing: %+v", p)
			}
			if p, _ := f.svc.Probe(ctx, st.ID, path, "not-the-password"); p.State != ProbeWrongPassword {
				t.Fatalf("probe wrong password: %+v", p)
			}

			// 恢复凭据：按里面写的方式，用原版 restic 能打开这个仓库（M1 验收）
			text, filename, err := f.svc.Kit(ctx, r.ID)
			if err != nil || !strings.HasPrefix(filename, "easybackup-recovery-") || !strings.Contains(text, pw) {
				t.Fatalf("kit: %v %q", err, filename)
			}
			stockRestic(t, text, st, path, pw)
			if r, _ := f.svc.Get(ctx, r.ID); r.KitDownloadedAt == nil {
				t.Fatal("kit download not recorded")
			}

			// 删除记录后，用同一个密码再连接，是“已有仓库”
			if err := f.svc.Delete(ctx, r.ID); err != nil {
				t.Fatal(err)
			}
			r2, created, err := f.svc.Create(ctx, CreateRequest{Name: "again", StorageID: st.ID, Path: path, Password: pw})
			if err != nil || created || r2.ResticID != r.ResticID {
				t.Fatalf("connect existing: %+v %v %v", r2, created, err)
			}
			if _, _, err := f.svc.Create(ctx, CreateRequest{Name: "wrong", StorageID: st.ID, Path: path + "/../" + path, Password: pw}); err == nil {
				t.Fatal("path with .. accepted")
			}

			// 数据库文件里搜不到仓库密码和存储密钥的明文（M1 验收）
			f.db.Close()
			for _, p := range []string{f.dbPath, f.dbPath + "-wal"} {
				b, _ := os.ReadFile(p)
				for _, secret := range []string{pw, "eb-test-secret-123", "eb-dav-pass-123"} {
					if bytes.Contains(b, []byte(secret)) {
						t.Fatalf("%q in plain text in %s", secret, filepath.Base(p))
					}
				}
			}
			// 运行日志里也没有
			entries, _ := os.ReadDir(f.logDir)
			for _, e := range entries {
				b, _ := os.ReadFile(filepath.Join(f.logDir, e.Name()))
				if bytes.Contains(b, []byte(pw)) {
					t.Fatalf("password in run log %s", e.Name())
				}
			}
		})
	}
}

// stockRestic 不经过 EasyBackup，按恢复凭据里的写法直接调用 restic 列出快照。
func stockRestic(t *testing.T, kit string, st *storage.Storage, path, pw string) {
	t.Helper()
	cmd := exec.Command(bin("restic"), "--no-cache", "snapshots")
	env := []string{"RESTIC_PASSWORD=" + pw, "SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "PATH=" + filepath.Dir(bin("rclone")) + string(os.PathListSeparator) + os.Getenv("PATH")}
	url := storage.RepoURL(st, path)
	if !strings.Contains(kit, url) {
		t.Fatalf("kit does not contain the repository url %q", url)
	}
	env = append(env, "RESTIC_REPOSITORY="+url)
	if st.Type == storage.TypeS3 {
		env = append(env, "AWS_ACCESS_KEY_ID="+st.Config.AccessKey, "AWS_SECRET_ACCESS_KEY="+st.Secret.SecretKey)
		cmd.Args = append(cmd.Args[:1], "-o", "s3.bucket-lookup="+st.Config.BucketLookup, "--no-cache", "snapshots")
	} else {
		// 取恢复凭据里缩进的那一段配置，原样保存成 rclone.conf
		var conf []string
		for _, line := range strings.Split(kit, "\n") {
			if strings.HasPrefix(line, "    ") {
				conf = append(conf, strings.TrimPrefix(line, "    "))
			}
		}
		file := filepath.Join(t.TempDir(), "rclone.conf")
		if err := os.WriteFile(file, []byte(strings.Join(conf, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		env = append(env, "RCLONE_CONFIG="+file)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("stock restic: %v\n%s", err, out)
	}
}

func TestUnreachableHint(t *testing.T) {
	s := &Service{}
	err := errors.New("Fatal: create repository at rclone:eb:quark/x failed: rclone: ERROR : Create repo failed to Mkdir: 403 Forbidden")
	for typ, want := range map[string]any{storage.TypeOpenList: "openlist_forbidden", storage.TypeWebDAV: "webdav_forbidden", storage.TypeS3: nil} {
		var e *apierr.Error
		errors.As(s.unreachable(&storage.Storage{Type: typ}, err), &e)
		if e.Code != "repository_unreachable" || e.Details["hint"] != want || e.Details["message"] == "" {
			t.Errorf("%s: %+v", typ, e)
		}
	}
	var e *apierr.Error
	errors.As(s.unreachable(&storage.Storage{Type: storage.TypeOpenList}, errors.New("connection refused")), &e)
	if _, ok := e.Details["hint"]; ok {
		t.Errorf("hint without 403: %+v", e)
	}
}

// 下载：真实的 restic 从测试端点读出快照，打成 zip 和 tar，内容与源文件一致（docs/03 §6.1）。
func TestDownload(t *testing.T) {
	endpoints(t)
	ctx := context.Background()
	f := newFixture(t)
	st, err := f.storages.Create(ctx, &storage.Storage{Name: "s3", Type: storage.TypeS3, Config: storage.Config{Preset: "minio",
		Endpoint: "http://127.0.0.1:19000", Bucket: "eb-test", AccessKey: "eb-test-key"}, Secret: storage.Secret{SecretKey: "eb-test-secret-123"}, BasePath: "it"})
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := f.svc.Create(ctx, CreateRequest{Name: "dl", StorageID: st.ID, Path: "dl-" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", "-"), Password: GeneratePassword()})
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "photos")
	if err := os.MkdirAll(filepath.Join(src, "2024"), 0o750); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"说明.txt": "家里的照片\n", "2024/a.bin": strings.Repeat("x", 300000)}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(src, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := f.svc.Open(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.Repo.Backup(ctx, restic.BackupRequest{Paths: []string{src}}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RefreshSnapshots(ctx, c); err != nil {
		t.Fatal(err)
	}
	c.Close()
	snaps, _ := f.svc.RepositorySnapshots(ctx, r.ID)
	if len(snaps) != 1 {
		t.Fatalf("snapshots %d", len(snaps))
	}
	sn := snaps[0]

	var buf bytes.Buffer
	var filename string
	err = f.svc.Download(ctx, DownloadRequest{RepositoryID: r.ID, SnapshotID: sn.ID, PlanName: "照片", Format: restic.ArchiveZip},
		func(name string) { filename = name }, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filename, "照片-") || !strings.HasSuffix(filename, "-"+sn.ShortID+".zip") {
		t.Fatalf("filename %q", filename)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		rc, _ := zf.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		// 包里的路径是快照里的绝对路径去掉开头的 /（Windows 上盘符变成一级目录）
		for name := range files {
			if strings.HasSuffix(zf.Name, "/photos/"+name) {
				got[name] = string(b)
			}
		}
	}
	for name, body := range files {
		if got[name] != body {
			t.Errorf("%s: got %d bytes, want %d", name, len(got[name]), len(body))
		}
	}

	buf.Reset()
	if err := f.svc.Download(ctx, DownloadRequest{RepositoryID: r.ID, SnapshotID: sn.ID, Format: restic.ArchiveTar}, func(name string) { filename = name }, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filename, "snapshot-") || !strings.HasSuffix(filename, ".tar") {
		t.Fatalf("tar filename %q", filename)
	}
	tr := tar.NewReader(&buf)
	n := 0
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		if h.Typeflag == tar.TypeReg {
			n++
		}
	}
	if n != len(files) {
		t.Fatalf("tar has %d files", n)
	}

	// 仓库正在运行别的操作时不能下载；格式、快照 ID 不对时 400
	// 锁很快释放时等它（备份后的统计刷新）；一直拿不到时 ErrBusy
	release, _ := f.engine.TryLock("repo:" + r.ID)
	go func() { time.Sleep(time.Second); release() }()
	if err := f.svc.Download(ctx, DownloadRequest{RepositoryID: r.ID, SnapshotID: sn.ID, Format: restic.ArchiveZip, CheckOnly: true}, func(string) {}, io.Discard); err != nil {
		t.Fatalf("lock released after a second: %v", err)
	}
	release, _ = f.engine.TryLock("repo:" + r.ID)
	start := time.Now()
	if err := f.svc.Download(ctx, DownloadRequest{RepositoryID: r.ID, SnapshotID: sn.ID, Format: restic.ArchiveZip}, func(string) {}, io.Discard); !errors.Is(err, ErrBusy) || time.Since(start) < downloadLockWait {
		t.Fatalf("busy: %v after %v", err, time.Since(start))
	}
	release()
	called := false
	if err := f.svc.Download(ctx, DownloadRequest{RepositoryID: r.ID, SnapshotID: sn.ID, Format: restic.ArchiveZip, CheckOnly: true}, func(string) { called = true }, io.Discard); err != nil || called {
		t.Fatalf("check only: %v called=%v", err, called)
	}
	if err := f.svc.Download(ctx, DownloadRequest{RepositoryID: r.ID, SnapshotID: sn.ID, Format: "rar"}, func(string) {}, io.Discard); code(err) != apierr.CodeBadRequest {
		t.Fatalf("format: %v", err)
	}
	if err := f.svc.Download(ctx, DownloadRequest{RepositoryID: r.ID, SnapshotID: "latest", Format: restic.ArchiveZip}, func(string) {}, io.Discard); code(err) != apierr.CodeBadRequest {
		t.Fatalf("latest: %v", err)
	}
	if err := f.svc.Download(ctx, DownloadRequest{RepositoryID: r.ID, SnapshotID: strings.Repeat("0", 64), Format: restic.ArchiveZip}, func(string) {}, io.Discard); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("unknown snapshot: %v", err)
	}
}

func TestDownloadName(t *testing.T) {
	sn := Snapshot{ShortID: "1a2b3c4d", Time: time.Date(2026, 12, 18, 3, 0, 0, 0, time.Local)}
	if got := downloadName(`照片/a:b`, sn, "zip"); got != "照片_a_b-20261218-030000-1a2b3c4d.zip" {
		t.Fatalf("%q", got)
	}
	if got := downloadName(" ", sn, "tar"); got != "snapshot-20261218-030000-1a2b3c4d.tar" {
		t.Fatalf("%q", got)
	}
}
