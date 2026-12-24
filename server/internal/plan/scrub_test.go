package plan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"easybackup/internal/apierr"
	"easybackup/internal/engine"
	"easybackup/internal/repository"
	"easybackup/internal/restic"
	"easybackup/internal/storage"
)

func waitRun(t *testing.T, f *fixture, id string) *engine.Record {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		r, err := f.engine.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != engine.StatusQueued && r.Status != engine.StatusRunning {
			return r
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatal("run did not finish")
	return nil
}

func scrubSummary(t *testing.T, r *engine.Record) ScrubSummary {
	t.Helper()
	var s ScrubSummary
	if err := json.Unmarshal(r.Summary, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// corrupt 改掉文件里的 1 个字节，再把修改时间改回原值：模拟存储介质上的位衰减（docs/05 §14.2）。
// sameFile 判断文件的内容是不是 want。
func sameFile(t *testing.T, p string, want []byte) bool {
	t.Helper()
	got, err := os.ReadFile(p)
	return err == nil && bytes.Equal(got, want)
}

func corrupt(t *testing.T, p string) {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	b[len(b)/2] ^= 0xff
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func TestScrub(t *testing.T) {
	endpoints(t)
	f := newFixture(t)
	ctx := context.Background()
	f.repos.SetRoots(repository.Roots{Source: f.sources, Restore: t.TempDir()})
	unique := strings.ReplaceAll(time.Now().Format("150405.000"), ".", "-")
	dav, err := f.storages.Create(ctx, &storage.Storage{Name: "dav", Type: storage.TypeWebDAV, Config: storage.Config{URL: "http://127.0.0.1:19001", User: "eb-dav"},
		Secret: storage.Secret{Password: "eb-dav-pass-123"}, BasePath: "scrub-it"})
	if err != nil {
		t.Fatal(err)
	}
	repo, _, err := f.repos.Create(ctx, repository.CreateRequest{Name: "dav-repo", StorageID: dav.ID, Path: unique, Password: repository.GeneratePassword()})
	if err != nil {
		t.Fatal(err)
	}
	photos := filepath.Join(f.sources, "photos", "2024")
	for _, n := range []string{"a.jpg", "b.jpg", "c.jpg", "d.jpg"} {
		writeRandom(t, filepath.Join(photos, n), 256<<10)
	}
	p, err := f.svc.Create(ctx, Input{Name: "photos", Enabled: true, Sources: []string{"photos"}, Targets: []string{repo.ID},
		Scrub: &Scrub{Enabled: true, Cron: "0 4 1 * *"}})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Scrub.Enabled || f.svc.NextScrub(p.ID).IsZero() {
		t.Fatalf("scrub not scheduled: %+v", p.Scrub)
	}

	// 没有基准快照时失败并说明原因
	id, err := f.svc.StartScrub(ctx, p.ID, engine.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if r := waitRun(t, f, id); r.Status != engine.StatusFailed || !strings.Contains(r.Error, "run a backup first") {
		t.Fatalf("no baseline: %s %s", r.Status, r.Error)
	}

	backup := func() *engine.Record {
		t.Helper()
		group, _, err := f.svc.Run(ctx, p.ID, engine.TriggerManual)
		if err != nil {
			t.Fatal(err)
		}
		r := waitGroup(t, f, group)[0]
		if r.Status != engine.StatusSuccess {
			t.Fatalf("backup %s %s\n%s", r.Status, r.Error, f.runLog(r.ID))
		}
		return r
	}
	backup()
	good, _ := os.ReadFile(filepath.Join(photos, "a.jpg"))

	scrub := func() (*engine.Record, ScrubSummary) {
		t.Helper()
		id, err := f.svc.StartScrub(ctx, p.ID, engine.TriggerManual)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.StartScrub(ctx, p.ID, engine.TriggerSchedule); !errors.Is(err, ErrScrubRunning) {
			t.Fatalf("overlap: %v", err)
		}
		r := waitRun(t, f, id)
		if r.Status != engine.StatusSuccess && r.Status != engine.StatusWarning {
			t.Fatalf("scrub %s %s\n%s", r.Status, r.Error, f.runLog(r.ID))
		}
		return r, scrubSummary(t, r)
	}

	// 什么都没变：成功，没有发现
	if r, s := scrub(); r.Status != engine.StatusSuccess || s.SuspectCount != 0 || s.Changed != 0 || s.BaselineID == "" {
		t.Fatalf("clean: %s %+v", r.Status, s)
	}

	// a、b 坏了（大小、修改时间不变），c 正常修改过：只报告 a、b
	corrupt(t, filepath.Join(photos, "a.jpg"))
	corrupt(t, filepath.Join(photos, "b.jpg"))
	writeRandom(t, filepath.Join(photos, "c.jpg"), 128<<10)
	r, s := scrub()
	if r.Status != engine.StatusWarning || s.SuspectCount != 2 || len(s.Suspects) != 2 || s.Changed != 1 {
		t.Fatalf("corrupted: %s %+v\n%s", r.Status, s, f.runLog(r.ID))
	}
	if !strings.HasSuffix(s.Suspects[0].Path, "/photos/2024/a.jpg") || !strings.HasSuffix(s.Suspects[1].Path, "/photos/2024/b.jpg") || s.Suspects[0].Size != 256<<10 {
		t.Fatalf("suspects %+v", s.Suspects)
	}
	baseline := s.BaselineID

	// 仓库里没有留下临时快照，缓存里也没有
	c, err := f.repos.Open(ctx, repo.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	left, err := c.Session.Repo.Snapshots(ctx, restic.SnapshotFilter{Tags: []string{restic.ScrubTag(p.ID)}})
	c.Close()
	if err != nil || len(left) != 0 {
		t.Fatalf("temporary snapshots left: %d %v", len(left), err)
	}
	if list, _ := f.repos.RepositorySnapshots(ctx, repo.ID); len(list) != 1 {
		t.Fatalf("snapshot cache has %d snapshots", len(list))
	}

	// 之后的普通备份以正常快照为基准：a、b 不重新读取（沿用好的内容），c 是修改过的。
	// 只在 Windows 上测：Linux 上模拟损坏要写文件，会改 ctime，restic 看到 ctime 变了会重新读、存下坏的内容；
	// 真实的位衰减不改 ctime（docs/05 §14.11）
	if runtime.GOOS == "windows" {
		b := summaryOf(t, backup())
		if b.Backup.FilesChanged != 1 || b.Backup.FilesUnmodified != 3 {
			t.Fatalf("backup after scrub: %+v", b.Backup)
		}
		// 第二次备份后基准变成新快照，a、b 在里面仍然是好的内容，再检查还会报告
		r, s = scrub()
		if s.SuspectCount != 2 || s.BaselineID == baseline {
			t.Fatalf("second scrub: %+v", s)
		}
	}

	// 只恢复疑似损坏的文件：恢复出来的是好的内容，别的文件不恢复
	rid, err := f.svc.RestoreSuspects(ctx, p.ID, []string{s.Suspects[0].Path})
	if err != nil {
		t.Fatal(err)
	}
	rr := waitRun(t, f, rid)
	if rr.Status != engine.StatusSuccess {
		t.Fatalf("restore %s %s\n%s", rr.Status, rr.Error, f.runLog(rr.ID))
	}
	var rs repository.RestoreSummary
	json.Unmarshal(rr.Summary, &rs)
	var restored []string
	filepath.Walk(filepath.FromSlash(rs.Target), func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			restored = append(restored, p)
		}
		return nil
	})
	if len(restored) != 1 || !strings.HasSuffix(filepath.ToSlash(restored[0]), "/photos/2024/a.jpg") {
		t.Fatalf("restored %q (%+v)\n%s", restored, rs, f.runLog(rr.ID))
	}
	if got, _ := os.ReadFile(restored[0]); string(got) != string(good) {
		t.Fatal("restored content is not the good version")
	}
	if _, err := f.svc.RestoreSuspects(ctx, p.ID, []string{"/sources/photos/2024/d.jpg"}); err == nil {
		t.Fatal("restoring a file that was not reported should be refused")
	}

	// 预览：源目录里现在的是坏的内容，基准快照里和恢复出来的是好的；没有报告的文件不给看（docs/05 §14.12）
	a := s.Suspects[0].Path
	bad, _ := os.ReadFile(filepath.Join(photos, "a.jpg"))
	if pth, err := f.svc.SourceFile(ctx, p.ID, a); err != nil || !sameFile(t, pth, bad) {
		t.Fatalf("source file %q %v", pth, err)
	}
	var dumped bytes.Buffer
	started := false
	if err := f.svc.DumpBaseline(ctx, p.ID, a, func() { started = true }, &dumped); err != nil || !started || !bytes.Equal(dumped.Bytes(), good) {
		t.Fatalf("baseline version: %v started=%v %d bytes", err, started, dumped.Len())
	}
	if pth, err := f.svc.RestoredFile(ctx, rid, a); err != nil || !sameFile(t, pth, good) {
		t.Fatalf("restored file %q %v", pth, err)
	}
	for _, x := range []string{"/sources/photos/2024/d.jpg", filepath.ToSlash(filepath.Join(photos, "d.jpg")), "../../etc/passwd"} {
		if _, err := f.svc.SourceFile(ctx, p.ID, x); err == nil {
			t.Fatalf("source file %s not reported but served", x)
		}
		if _, err := f.svc.RestoredFile(ctx, rid, x); err == nil {
			t.Fatalf("restored file %s not restored but served", x)
		}
	}

	// 覆盖源文件：b 不是这次恢复的，不接受；源文件在检查后改过时拒绝
	if _, err := f.svc.ReplaceSources(ctx, rid, []string{s.Suspects[1].Path}); err == nil {
		t.Fatal("replacing a file that was not restored by this run should be refused")
	}
	ap := filepath.Join(photos, "a.jpg")
	st, _ := os.Stat(ap)
	os.Chtimes(ap, time.Now(), st.ModTime().Add(time.Second))
	if _, err := f.svc.ReplaceSources(ctx, rid, nil); apierr.From(err).Code != ErrSourceChanged.Code {
		t.Fatalf("source changed after the check: %v", err)
	}
	os.Chtimes(ap, time.Now(), st.ModTime())
	// 覆盖后源文件是好的内容、修改时间不变，坏的那份留在恢复目录里
	xid, err := f.svc.ReplaceSources(ctx, rid, nil)
	if err != nil {
		t.Fatal(err)
	}
	xr := waitRun(t, f, xid)
	var xs ReplaceSummary
	json.Unmarshal(xr.Summary, &xs)
	if xr.Status != engine.StatusSuccess || xs.Mode != ModeReplace || len(xs.Files) != 1 || xs.Files[0].Backup == "" {
		t.Fatalf("replace %s %s %+v\n%s", xr.Status, xr.Error, xs, f.runLog(xr.ID))
	}
	if !sameFile(t, ap, good) || !sameFile(t, filepath.FromSlash(xs.Files[0].Backup), bad) {
		t.Fatal("after replacing: the source should be the good version and the copy the bad one")
	}
	if now, _ := os.Stat(ap); !now.ModTime().Equal(st.ModTime()) {
		t.Fatalf("modification time %v, want %v", now.ModTime(), st.ModTime())
	}
	if left, _ := filepath.Glob(filepath.Join(photos, ".easybackup-replace-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %q", left)
	}
	if _, err := f.svc.ReplaceSources(ctx, rid, nil); apierr.From(err).Code != ErrAlreadyReplaced.Code {
		t.Fatalf("replace twice: %v", err)
	}
	if _, err := f.svc.ReplaceSources(ctx, xid, nil); err == nil {
		t.Fatal("a replace run is not a restore of selected files")
	}

	// 忽略 b：不再报告；它的元数据变了以后重新参与检查
	if _, err := f.svc.AddIgnores(ctx, p.ID, []string{s.Suspects[1].Path}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddIgnores(ctx, p.ID, []string{"/sources/x"}); err == nil {
		t.Fatal("ignoring a file that was not reported should be refused")
	}
	// a 已经换回好的内容，不再报告
	if _, s = scrub(); s.SuspectCount != 0 || s.Ignored != 1 {
		t.Fatalf("ignored: %+v", s)
	}
	bp := filepath.Join(photos, "b.jpg")
	later := time.Now().Add(-time.Hour)
	os.Chtimes(bp, later, later)
	backup()
	corrupt(t, bp)
	if _, s = scrub(); s.Ignored != 0 || !strings.HasSuffix(s.Suspects[len(s.Suspects)-1].Path, "/b.jpg") {
		t.Fatalf("ignored file whose metadata changed should be checked again: %+v", s)
	}

	// 中断后留下的临时快照，下一次检查会清掉
	c, _ = f.repos.Open(ctx, repo.ID, nil)
	_, err = c.Session.Repo.Backup(ctx, restic.BackupRequest{Host: scrubHost("easybackup"), Tags: []string{restic.ScrubTag(p.ID)}, Paths: []string{filepath.ToSlash(photos)}})
	c.Close()
	if err != nil {
		t.Fatal(err)
	}
	r, _ = scrub()
	if !strings.Contains(f.runLog(r.ID), "removing 1 temporary snapshot") {
		t.Fatalf("leftover not removed:\n%s", f.runLog(r.ID))
	}

	// 检查用的仓库被移出目标后，设置跟着回到第一个目标；删除任务时去掉计划
	if _, err := f.svc.Update(ctx, p.ID, Input{Name: "photos", Enabled: false, Sources: []string{"photos"}, Targets: []string{repo.ID},
		Scrub: &Scrub{Enabled: true, Cron: "bad"}}); err == nil {
		t.Fatal("bad scrub cron accepted")
	}
	if p, err = f.svc.Update(ctx, p.ID, Input{Name: "photos", Enabled: false, Sources: []string{"photos"}, Targets: []string{repo.ID}}); err != nil {
		t.Fatal(err)
	}
	if !p.Scrub.Enabled || !f.svc.NextScrub(p.ID).IsZero() {
		t.Fatalf("a disabled plan keeps its scrub setting but is not scheduled: %+v", p.Scrub)
	}
}
