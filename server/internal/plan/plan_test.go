package plan

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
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
	"easybackup/internal/db/store"
	"easybackup/internal/engine"
	"easybackup/internal/events"
	"easybackup/internal/logging"
	"easybackup/internal/notify"
	"easybackup/internal/repository"
	"easybackup/internal/restic"
	"easybackup/internal/scheduler"
	"easybackup/internal/secrets"
	"easybackup/internal/storage"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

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
	repos    *repository.Service
	storages *storage.Service
	engine   *engine.Engine
	sources  string
	logDir   string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(context.Background(), filepath.Join(dir, "easybackup.db"), quiet)
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secrets.NewBox(bytes.Repeat([]byte{7}, secrets.MasterKeySize))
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
	sched := scheduler.New(time.UTC, quiet)
	sched.Start()
	t.Cleanup(func() { sched.Stop(); cancel(); eng.Wait(); d.Close() })
	repos := repository.NewService(d, box, sec, st, eng, ev, quiet)
	sources := filepath.Join(dir, "sources")
	os.MkdirAll(filepath.Join(sources, "photos", "2024"), 0o755)
	os.MkdirAll(filepath.Join(sources, "docs"), 0o755)
	svc := NewService(d, repos, eng, sched, ev, quiet, sources)
	return &fixture{svc: svc, repos: repos, storages: st, engine: eng, sources: sources, logDir: logDir}
}

func code(err error) string {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestValidate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for name, in := range map[string]Input{
		"no name":     {Sources: []string{"docs"}, Targets: []string{"x"}},
		"no sources":  {Name: "a", Targets: []string{"x"}},
		"root itself": {Name: "a", Sources: []string{""}, Targets: []string{"x"}},
		"escape":      {Name: "a", Sources: []string{"../x"}, Targets: []string{"x"}},
		"missing":     {Name: "a", Sources: []string{"nope"}, Targets: []string{"x"}},
		"bad cron":    {Name: "a", Sources: []string{"docs"}, Cron: "0 25 * * *", Targets: []string{"x"}},
		"no targets":  {Name: "a", Sources: []string{"docs"}},
		"bad target":  {Name: "a", Sources: []string{"docs"}, Targets: []string{"x"}},
		"bad exclude": {Name: "a", Sources: []string{"docs"}, Excludes: []string{"[abc"}, Targets: []string{"x"}},
	} {
		if _, err := f.svc.Create(ctx, in); code(err) != apierr.CodeBadRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
	// 规范化：去掉重复和嵌在别的源目录里的，排除规则去掉空行和注释
	in := Input{Name: " a ", Sources: []string{"photos/", "photos/2024", "./docs", "docs"}, Excludes: []string{"", "# comment", " *.tmp "}}
	if err := f.svc.validate(ctx, &in); err == nil || !strings.Contains(err.Error(), "repository") {
		t.Fatalf("validate without targets: %v", err)
	}
	if in.Name != "a" || strings.Join(in.Sources, ",") != "photos,docs" || strings.Join(in.Excludes, ",") != "*.tmp" {
		t.Fatalf("%+v", in)
	}
}

// TestNotifyRule：请求里没有给通知的事件时用默认值（警告和失败）；修改时不传通知设置保持原值。
func TestNotifyRule(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	q := f.svc.db.Queries()
	if err := q.CreateStorage(ctx, store.CreateStorageParams{ID: "s1", Name: "s", Type: "s3", ConfigJson: "{}", SecretEnc: []byte{}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateRepository(ctx, store.CreateRepositoryParams{ID: "r1", Name: "r", StorageID: "s1", Path: "p", PasswordEnc: []byte{}, OptionsJson: "{}", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	in := Input{Name: "a", Sources: []string{"docs"}, Targets: []string{"r1"}, Notify: &notify.Rule{}}
	p, err := f.svc.Create(ctx, in)
	if err != nil || strings.Join(p.Notify.Events, ",") != "warning,failed,scrub" || p.Notify.Channels == nil {
		t.Fatalf("%+v %v", p, err)
	}
	in.Notify = &notify.Rule{Channels: []string{}, Events: []string{}}
	if p, err = f.svc.Update(ctx, p.ID, in); err != nil || len(p.Notify.Events) != 0 {
		t.Fatalf("explicit empty events: %+v %v", p.Notify, err)
	}
	in.Notify = nil
	if p, err = f.svc.Update(ctx, p.ID, in); err != nil || len(p.Notify.Events) != 0 {
		t.Fatalf("kept: %+v %v", p.Notify, err)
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

func waitGroup(t *testing.T, f *fixture, group string) []*engine.Record {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		runs, err := f.engine.Group(context.Background(), group)
		if err != nil {
			t.Fatal(err)
		}
		st := engine.GroupStatus(runs)
		if st != engine.StatusQueued && st != engine.StatusRunning {
			return runs
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatal("group did not finish")
	return nil
}

func (f *fixture) runLog(id string) string {
	b, _ := os.ReadFile(filepath.Join(f.logDir, id+".log"))
	return string(b)
}

func writeRandom(t *testing.T, path string, n int) {
	t.Helper()
	b := make([]byte, n)
	rand.Read(b)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func summaryOf(t *testing.T, r *engine.Record) Summary {
	t.Helper()
	var s Summary
	if err := json.Unmarshal(r.Summary, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestBackupTwoTargets(t *testing.T) {
	endpoints(t)
	f := newFixture(t)
	ctx := context.Background()
	unique := strings.ReplaceAll(time.Now().Format("150405.000"), ".", "-")

	s3, err := f.storages.Create(ctx, &storage.Storage{Name: "s3", Type: storage.TypeS3, Config: storage.Config{Preset: "minio",
		Endpoint: "http://127.0.0.1:19000", Bucket: "eb-test", AccessKey: "eb-test-key"}, Secret: storage.Secret{SecretKey: "eb-test-secret-123"}, BasePath: "plan-it"})
	if err != nil {
		t.Fatal(err)
	}
	dav, err := f.storages.Create(ctx, &storage.Storage{Name: "dav", Type: storage.TypeWebDAV, Config: storage.Config{URL: "http://127.0.0.1:19001", User: "eb-dav"},
		Secret: storage.Secret{Password: "eb-dav-pass-123"}, BasePath: "plan-it"})
	if err != nil {
		t.Fatal(err)
	}
	r1, _, err := f.repos.Create(ctx, repository.CreateRequest{Name: "s3-repo", StorageID: s3.ID, Path: unique, Password: repository.GeneratePassword()})
	if err != nil {
		t.Fatal(err)
	}
	r2, _, err := f.repos.Create(ctx, repository.CreateRequest{Name: "dav-repo", StorageID: dav.ID, Path: unique, Password: repository.GeneratePassword()})
	if err != nil {
		t.Fatal(err)
	}

	photos := filepath.Join(f.sources, "photos")
	for i := range 5 {
		writeRandom(t, filepath.Join(photos, "2024", "img"+string(rune('a'+i))+".bin"), 512<<10)
	}
	os.WriteFile(filepath.Join(photos, "skip.tmp"), []byte("excluded"), 0o644)
	p, err := f.svc.Create(ctx, Input{Name: "photos", Enabled: true, Sources: []string{"photos"}, Excludes: []string{"*.tmp"},
		Retention: Retention{Last: 2}, Targets: []string{r1.ID, r2.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repos.Delete(ctx, r1.ID); code(err) != "repository_in_use" {
		t.Fatalf("delete a repository used by a plan: %v", err)
	}

	run := func() []*engine.Record {
		t.Helper()
		group, ids, err := f.svc.Run(ctx, p.ID, engine.TriggerManual)
		if err != nil || len(ids) != 2 {
			t.Fatal(ids, err)
		}
		// 已经在排队或运行：再次触发被拒绝（docs/03 §5.2）
		if _, _, err := f.svc.Run(ctx, p.ID, engine.TriggerSchedule); !errors.Is(err, ErrRunning) {
			t.Fatalf("overlap: %v", err)
		}
		runs := waitGroup(t, f, group)
		for _, r := range runs {
			if r.Status != engine.StatusSuccess {
				t.Fatalf("%s: %s %s\n%s", r.RepositoryID, r.Status, r.Error, f.runLog(r.ID))
			}
		}
		return runs
	}

	// 第一次：两个目标各生成一个快照
	first := run()
	if first[0].RepositoryID != r1.ID || first[1].RepositoryID != r2.ID {
		t.Fatal("targets not in order")
	}
	for _, r := range first {
		s := summaryOf(t, r)
		if s.Backup == nil || s.Backup.FilesNew != 5 || r.SnapshotID == "" {
			t.Fatalf("first backup summary %+v", s.Backup)
		}
	}
	// 第二次：改一个文件、加一个文件，新增的数据量与改动的大小相当
	writeRandom(t, filepath.Join(photos, "2024", "imga.bin"), 512<<10)
	writeRandom(t, filepath.Join(photos, "new.bin"), 256<<10)
	second := run()
	for _, r := range second {
		s := summaryOf(t, r)
		if s.Backup.FilesNew != 1 || s.Backup.FilesChanged != 1 || s.Backup.DataAdded < 700<<10 || s.Backup.DataAdded > 900<<10 {
			t.Fatalf("second backup: new %d changed %d added %d", s.Backup.FilesNew, s.Backup.FilesChanged, s.Backup.DataAdded)
		}
	}
	snaps, _ := f.repos.PlanSnapshots(ctx, p.ID)
	if len(snaps) != 4 {
		t.Fatalf("%d snapshots after two runs", len(snaps))
	}
	for _, sn := range snaps {
		if strings.Contains(strings.Join(sn.Paths, ","), "skip.tmp") || sn.PlanID != p.ID {
			t.Fatalf("%+v", sn)
		}
	}

	// 锁定 s3 上最早的一个，再运行两次：保留最近 2 个，锁定的仍然在（docs/05 M2 验收）
	var oldest repository.Snapshot
	for _, sn := range snaps {
		if sn.RepositoryID == r1.ID && (oldest.ID == "" || sn.Time.Before(oldest.Time)) {
			oldest = sn
		}
	}
	pinned, err := f.repos.SetPinned(ctx, r1.ID, oldest.ID, true)
	if err != nil || !pinned.Pinned || pinned.ID == oldest.ID {
		t.Fatalf("pin: %+v %v", pinned, err)
	}
	run()
	third := run()
	if s := summaryOf(t, third[0]); s.Removed == 0 {
		t.Fatalf("retention removed nothing: %+v", s)
	}
	count := map[string]int{}
	snaps, _ = f.repos.PlanSnapshots(ctx, p.ID)
	foundPinned := false
	for _, sn := range snaps {
		count[sn.RepositoryID]++
		if sn.ID == pinned.ID && sn.Pinned {
			foundPinned = true
		}
	}
	if count[r1.ID] != 3 || count[r2.ID] != 2 || !foundPinned {
		t.Fatalf("after retention: %v pinned kept %v", count, foundPinned)
	}
	// 取消锁定、删除快照
	unpinned, err := f.repos.SetPinned(ctx, r1.ID, pinned.ID, false)
	if err != nil || unpinned.Pinned {
		t.Fatalf("unpin %+v %v", unpinned, err)
	}
	if err := f.repos.DeleteSnapshot(ctx, r1.ID, unpinned.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.repos.RepositorySnapshots(ctx, r1.ID); len(list) != 2 {
		t.Fatalf("%d snapshots after delete", len(list))
	}

	// 一个目标的存储不可用：另一个照常完成，整次运行是部分成功（docs/05 M2 验收）
	bad := *dav
	bad.Config.URL = "http://127.0.0.1:19099"
	bad.Secret.Password = ""
	if _, err := f.storages.Update(ctx, dav.ID, &bad); err != nil {
		t.Fatal(err)
	}
	group, _, err := f.svc.Run(ctx, p.ID, engine.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	runs := waitGroup(t, f, group)
	if runs[0].Status != engine.StatusSuccess || runs[1].Status != engine.StatusFailed || engine.GroupStatus(runs) != engine.GroupPartial {
		t.Fatalf("partial: %s %s (%s)", runs[0].Status, runs[1].Status, runs[1].Error)
	}
	if last, _ := f.svc.Last(ctx, p.ID); last == nil || last.Status != engine.GroupPartial {
		t.Fatalf("last %+v", last)
	}

	// 取消：运行中取消，记为已取消；随后再运行能成功，说明仓库锁已经释放
	for i := range 40 {
		writeRandom(t, filepath.Join(f.sources, "docs", "big"+string(rune('a'+i%26))+string(rune('a'+i/26))+".bin"), 1<<20)
	}
	p2, err := f.svc.Create(ctx, Input{Name: "docs", Enabled: true, Sources: []string{"docs"}, Targets: []string{r1.ID}})
	if err != nil {
		t.Fatal(err)
	}
	group, ids, err := f.svc.Run(ctx, p2.ID, engine.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		if r, _ := f.engine.Get(ctx, ids[0]); r.Status == engine.StatusRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if err := f.engine.CancelGroup(ctx, group); err != nil {
		t.Fatal(err)
	}
	if runs := waitGroup(t, f, group); runs[0].Status != engine.StatusCancelled && runs[0].Status != engine.StatusSuccess {
		t.Fatalf("cancel: %s %s", runs[0].Status, runs[0].Error)
	}
	group, _, _ = f.svc.Run(ctx, p2.ID, engine.TriggerManual)
	if runs := waitGroup(t, f, group); runs[0].Status != engine.StatusSuccess {
		t.Fatalf("after cancel: %s %s\n%s", runs[0].Status, runs[0].Error, f.runLog(runs[0].ID))
	}

	// 任务删除后快照还在仓库里，只是不再属于任何任务的列表
	if err := f.svc.Delete(ctx, p2.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.repos.RepositorySnapshots(ctx, r1.ID); len(list) < 3 {
		t.Fatalf("snapshots gone after deleting the plan: %d", len(list))
	}
}

func TestSchedule(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// 没有仓库也能验证调度本身：直接看 NextRun
	in := Input{Name: "s", Enabled: true, Sources: []string{"docs"}, Cron: "*/5 * * * *"}
	if err := f.svc.validate(ctx, &in); err == nil {
		t.Fatal("validated without targets")
	}
	p := &Plan{ID: "p1", Enabled: true, Cron: "*/5 * * * *"}
	f.svc.schedule(p)
	next := f.svc.NextRun("p1")
	if next.IsZero() || next.Minute()%5 != 0 || time.Until(next) > 5*time.Minute {
		t.Fatalf("next %v", next)
	}
	p.Enabled = false
	f.svc.schedule(p)
	if !f.svc.NextRun("p1").IsZero() {
		t.Fatal("disabled plan still scheduled")
	}
}

// 恢复与维护（docs/05 M3）：恢复到新目录与源内容一致；恢复到原位置还原改坏的文件；删除快照并清理后占用下降；
// 校验记在仓库上；有过期的锁时备份自动解锁后成功。
func TestRestoreAndMaintenance(t *testing.T) {
	endpoints(t)
	f := newFixture(t)
	ctx := context.Background()
	restoreRoot := filepath.Join(filepath.Dir(f.sources), "restore")
	os.MkdirAll(restoreRoot, 0o755)
	f.repos.SetRoots(repository.Roots{Source: f.sources, Restore: restoreRoot})
	unique := strings.ReplaceAll(time.Now().Format("150405.000"), ".", "-")
	s3, err := f.storages.Create(ctx, &storage.Storage{Name: "s3", Type: storage.TypeS3, Config: storage.Config{Preset: "minio",
		Endpoint: "http://127.0.0.1:19000", Bucket: "eb-test", AccessKey: "eb-test-key"}, Secret: storage.Secret{SecretKey: "eb-test-secret-123"}, BasePath: "m3-it"})
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := f.repos.Create(ctx, repository.CreateRequest{Name: "s3-repo", StorageID: s3.ID, Path: unique, Password: repository.GeneratePassword()})
	if err != nil {
		t.Fatal(err)
	}
	docs := filepath.Join(f.sources, "docs")
	writeRandom(t, filepath.Join(docs, "a.bin"), 300<<10)
	os.MkdirAll(filepath.Join(docs, "sub"), 0o755)
	os.WriteFile(filepath.Join(docs, "sub", "note.txt"), []byte("hello"), 0o640)
	p, err := f.svc.Create(ctx, Input{Name: "docs", Enabled: true, Sources: []string{"docs"}, Targets: []string{r.ID}})
	if err != nil {
		t.Fatal(err)
	}
	backup := func() string {
		t.Helper()
		group, _, err := f.svc.Run(ctx, p.ID, engine.TriggerManual)
		if err != nil {
			t.Fatal(err)
		}
		runs := waitGroup(t, f, group)
		if runs[0].Status != engine.StatusSuccess {
			t.Fatalf("backup: %s %s\n%s", runs[0].Status, runs[0].Error, f.runLog(runs[0].ID))
		}
		return runs[0].SnapshotID
	}
	waitRun := func(id string) *engine.Record {
		t.Helper()
		deadline := time.Now().Add(2 * time.Minute)
		for time.Now().Before(deadline) {
			rec, _ := f.engine.Get(ctx, id)
			if rec.Status != engine.StatusQueued && rec.Status != engine.StatusRunning {
				return rec
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("run did not finish")
		return nil
	}
	snap1 := backup()

	// 恢复到新目录：/restore/<任务名>-<时间>-<短 ID>/<源目录的绝对路径>
	prep, err := f.repos.PrepareRestore(ctx, r.ID, snap1, "docs")
	if err != nil || prep.TotalSize < 300<<10 || !strings.Contains(prep.NewTarget, "docs-") || prep.RestoreFree <= 0 {
		t.Fatalf("prepare: %+v %v", prep, err)
	}
	id, err := f.repos.StartRestore(ctx, repository.RestoreRequest{RepositoryID: r.ID, SnapshotID: snap1, PlanName: "docs", Target: repository.RestoreNew, Verify: true})
	if err != nil {
		t.Fatal(err)
	}
	rec := waitRun(id)
	if rec.Status != engine.StatusSuccess || rec.Kind != engine.KindRestore {
		t.Fatalf("restore: %s %s\n%s", rec.Status, rec.Error, f.runLog(id))
	}
	var rs repository.RestoreSummary
	json.Unmarshal(rec.Summary, &rs)
	// Windows 上快照里的路径带盘符（/C/Users/...），Linux 上就是 /sources/docs
	rel := filepath.ToSlash(docs)
	if vol := filepath.VolumeName(docs); vol != "" {
		rel = "/" + strings.TrimSuffix(vol, ":") + strings.TrimPrefix(rel, vol)
	}
	restored := filepath.Join(filepath.FromSlash(rs.Target), filepath.FromSlash(rel))
	for _, name := range []string{"a.bin", filepath.Join("sub", "note.txt")} {
		want, _ := os.ReadFile(filepath.Join(docs, name))
		got, err := os.ReadFile(filepath.Join(restored, name))
		if err != nil || !bytes.Equal(want, got) {
			t.Fatalf("restored %s differs (%v) under %s", name, err, restored)
		}
	}

	// 恢复到原位置：改坏的文件被还原，之后新加的文件不受影响。Windows 上快照里的路径是 /C/...，
	// 恢复到 C:\ 会写到 C:\C\...，这一步只在 Linux（容器）上测
	if runtime.GOOS != "windows" {
		restoreOriginal(t, f, r, snap1, docs, waitRun)
	}
	if _, err := f.repos.StartRestore(ctx, repository.RestoreRequest{RepositoryID: r.ID, SnapshotID: snap1, Target: "/etc"}); code(err) != apierr.CodeBadRequest {
		t.Fatalf("arbitrary target accepted: %v", err)
	}

	// 删除快照并清理：占用的空间下降
	writeRandom(t, filepath.Join(docs, "big.bin"), 2<<20)
	snap2 := backup()
	before, _ := f.repos.Get(ctx, r.ID)
	if err := f.repos.DeleteSnapshot(ctx, r.ID, snap2); err != nil {
		t.Fatal(err)
	}
	pruneID, err := f.repos.StartPrune(ctx, r.ID, engine.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if rec := waitRun(pruneID); rec.Status != engine.StatusSuccess {
		t.Fatalf("prune: %s %s\n%s", rec.Status, rec.Error, f.runLog(pruneID))
	}
	after, _ := f.repos.Get(ctx, r.ID)
	if before.Stats == nil || after.Stats == nil || after.Stats.TotalSize >= before.Stats.TotalSize-(1<<20) {
		t.Fatalf("size did not drop: %+v -> %+v", before.Stats, after.Stats)
	}

	// 校验：结果记在仓库上
	checkID, err := f.repos.StartCheck(ctx, r.ID, engine.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if rec := waitRun(checkID); rec.Status != engine.StatusSuccess {
		t.Fatalf("check: %s %s", rec.Status, rec.Error)
	}
	if got, _ := f.repos.Get(ctx, r.ID); got.LastCheckStatus != repository.CheckOK || got.LastCheckAt == nil {
		t.Fatalf("check result not saved: %+v", got)
	}

	// 过期的锁：被强制结束的 backup 留下的锁挡住 prune，prune 自动清除过期的锁后重试成功（docs/03 §1.3）
	c, err := f.repos.Open(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	staleLock(t, c)
	pruneID, err = f.repos.StartPrune(ctx, r.ID, engine.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if rec := waitRun(pruneID); rec.Status != engine.StatusSuccess {
		t.Fatalf("prune with a stale lock: %s %s\n%s", rec.Status, rec.Error, f.runLog(pruneID))
	}
	if !strings.Contains(f.runLog(pruneID), "removing stale locks and retrying") {
		t.Fatalf("prune did not retry after unlock:\n%s", f.runLog(pruneID))
	}
	// 手动解锁：再留一个过期的锁，unlock 清除它
	staleLock(t, c)
	if err := f.repos.Unlock(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if n := countLocks(t, c); n != 0 {
		t.Fatalf("%d lock(s) left after unlock", n)
	}
	c.Close()
}

// staleLock 在仓库里留下一个过期的锁：restic backup --stdin 拿到锁后一直等标准输入，这时强制结束它，
// 锁文件留在仓库里。同一台主机上进程已经不存在的锁，restic 认为是过期的，unlock 会清除它。
// backup 拿的是共享锁，不挡别的 backup，挡的是 prune 这类要独占锁的操作。
func staleLock(t *testing.T, c *repository.Conn) {
	t.Helper()
	args := append([]string{"backup", "--stdin", "--stdin-filename", "stale.bin"}, c.Session.Repo.Opts.Args()...)
	cmd := exec.Command(bin("restic"), args...)
	cmd.Env = c.Session.Repo.Env.Environ()
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && countLocks(t, c) == 0 {
		time.Sleep(200 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if countLocks(t, c) == 0 {
		t.Fatal("no lock left in the repository")
	}
}

func countLocks(t *testing.T, c *repository.Conn) int {
	t.Helper()
	cmd := exec.Command(bin("restic"), append([]string{"list", "locks", "--no-lock"}, c.Session.Repo.Opts.Args()...)...)
	cmd.Env = c.Session.Repo.Env.Environ()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("list locks: %v", err)
	}
	return len(strings.Fields(string(out)))
}

func restoreOriginal(t *testing.T, f *fixture, r *repository.Repo, snap, docs string, waitRun func(string) *engine.Record) {
	t.Helper()
	os.WriteFile(filepath.Join(docs, "sub", "note.txt"), []byte("broken"), 0o640)
	os.WriteFile(filepath.Join(docs, "later.txt"), []byte("later"), 0o640)
	id, err := f.repos.StartRestore(context.Background(), repository.RestoreRequest{RepositoryID: r.ID, SnapshotID: snap, Target: repository.RestoreOriginal})
	if err != nil {
		t.Fatal(err)
	}
	if rec := waitRun(id); rec.Status != engine.StatusSuccess {
		t.Fatalf("restore original: %s %s\n%s", rec.Status, rec.Error, f.runLog(id))
	}
	if b, _ := os.ReadFile(filepath.Join(docs, "sub", "note.txt")); string(b) != "hello" {
		t.Fatalf("original file not restored: %q", b)
	}
	if _, err := os.Stat(filepath.Join(docs, "later.txt")); err != nil {
		t.Fatal("restore removed a file that is not in the snapshot")
	}
}
