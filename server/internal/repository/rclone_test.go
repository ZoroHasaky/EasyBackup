package repository

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"easybackup/internal/engine"
	"easybackup/internal/storage"
)

// buildFakeRclone 编译 testdata/fakerclone：改写配置里的 token 后再调用真正的 rclone。
func buildFakeRclone(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "rclone")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", out, "./testdata/fakerclone")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake rclone: %v\n%s", err, b)
	}
	return out
}

// TestRcloneTypeAndTokenWriteBack（M5 验收，docs/05 §8）：
//   - rclone 类型粘贴一段 WebDAV 配置，指向测试端点，自检通过
//   - 包装类型、多段配置被拒绝
//   - 替身 rclone 改写了配置里的 token：新令牌加密写回数据库
//   - 带 token 的存储，同时触发的两个操作排成先后执行（存储锁），即使并发上限是 2、仓库不同
func TestRcloneTypeAndTokenWriteBack(t *testing.T) {
	endpoints(t)
	ctx := context.Background()
	f := newFixture(t)

	// 包装类型、多段配置被拒绝，并说明原因
	for text, want := range map[string]string{
		"[c]\ntype = crypt\nremote = dav:x\npassword = x\n":          "wrapper remotes",
		"[a]\ntype = webdav\nurl = x\n[b]\ntype = webdav\nurl = y\n": "more than one section",
	} {
		_, err := f.storages.Create(ctx, &storage.Storage{Name: "bad", Type: storage.TypeRclone, Secret: storage.Secret{Rclone: text}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}

	// rclone config show 的输出：webdav，密码是 obscure 过的
	obscured, err := exec.Command(bin("rclone"), "obscure", "eb-dav-pass-123").Output()
	if err != nil {
		t.Fatal(err)
	}
	conf := "[mydav]\ntype = webdav\nurl = http://127.0.0.1:19001\nvendor = other\nuser = eb-dav\npass = " + strings.TrimSpace(string(obscured)) +
		"\ntoken = {\"access_token\":\"initial\"}\n"
	st, err := f.storages.Create(ctx, &storage.Storage{Name: "rc", Type: storage.TypeRclone, BasePath: "it-rclone", Secret: storage.Secret{Rclone: conf}})
	if err != nil {
		t.Fatal(err)
	}
	if st.Config.RcloneType != "webdav" || !st.HasOAuthToken() {
		t.Fatalf("%+v", st.Config)
	}
	unique := strings.ReplaceAll(time.Now().Format("150405.000"), ".", "-")
	r1, _, err := f.svc.Create(ctx, CreateRequest{Name: "rc1", StorageID: st.ID, Path: "a-" + unique, Password: GeneratePassword()})
	if err != nil {
		t.Fatal(err)
	}
	r2, _, err := f.svc.Create(ctx, CreateRequest{Name: "rc2", StorageID: st.ID, Path: "b-" + unique, Password: GeneratePassword()})
	if err != nil {
		t.Fatal(err)
	}
	if locks := Locks(r1, st); len(locks) != 2 || locks[1] != "storage:"+st.ID {
		t.Fatalf("locks %v", locks)
	}

	// 换成替身 rclone，并发上限 2
	fake := buildFakeRclone(t)
	logFile := filepath.Join(t.TempDir(), "fake.log")
	if err := os.WriteFile(filepath.Join(filepath.Dir(fake), "fakerclone.conf"), []byte(bin("rclone")+"\n"+logFile+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.storages.SetEngines(storage.Engines{Restic: bin("restic"), Rclone: fake, RunDir: f.storages.Engines().RunDir, CacheDir: f.storages.Engines().CacheDir})
	f.engine.SetConcurrency(2)

	before, _ := f.storages.Get(ctx, st.ID)
	id1, err := f.svc.StartSelftest(ctx, r1.ID, engine.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	id2, err := f.svc.StartSelftest(ctx, r2.ID, engine.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{id1, id2} {
		if rec := waitRun(t, f.engine, id); rec.Status != engine.StatusSuccess {
			log, _ := os.ReadFile(filepath.Join(f.logDir, id+".log"))
			t.Fatalf("selftest %s: %s\n%s", rec.Status, rec.Error, log)
		}
	}
	a, _ := f.engine.Get(ctx, id1)
	b, _ := f.engine.Get(ctx, id2)
	// 时间戳是毫秒：后一个可以在前一个结束的同一毫秒开始
	if a.FinishedAt.After(*b.StartedAt) && b.FinishedAt.After(*a.StartedAt) {
		t.Fatalf("the two operations overlapped: %v-%v and %v-%v", a.StartedAt, a.FinishedAt, b.StartedAt, b.FinishedAt)
	}
	// 替身每次启动的时间段也不重叠（restic 在一个操作里可能启动 rclone 多次）
	type span struct{ s, e int64 }
	var spans []span
	raw, _ := os.ReadFile(logFile)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		p := strings.Fields(line)
		if len(p) < 2 {
			continue
		}
		s, _ := strconv.ParseInt(p[0], 10, 64)
		e, _ := strconv.ParseInt(p[1], 10, 64)
		spans = append(spans, span{s, e})
	}
	if len(spans) < 2 {
		t.Fatalf("fake rclone ran %d times", len(spans))
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].s < spans[j].s })
	for i := 1; i < len(spans); i++ {
		if spans[i].s < spans[i-1].e {
			t.Fatalf("rclone processes overlapped: %v\n%s", spans, raw)
		}
	}

	// 新令牌加密写回：配置里的 token 变了，其余不变；数据库里没有令牌的明文
	after, err := f.storages.Get(ctx, st.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Secret.Rclone == before.Secret.Rclone || !strings.Contains(after.Secret.Rclone, `"access_token":"refreshed-`) ||
		!strings.Contains(after.Secret.Rclone, "user = eb-dav") {
		t.Fatalf("token not written back:\n%s", after.Secret.Rclone)
	}
	f.db.Close()
	for _, p := range []string{f.dbPath, f.dbPath + "-wal"} {
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), "refreshed-") {
			t.Fatalf("refreshed token in plain text in %s", filepath.Base(p))
		}
	}
}
