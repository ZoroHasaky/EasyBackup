package engine

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"easybackup/internal/db"
	"easybackup/internal/events"
	"easybackup/internal/logging"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type fixture struct {
	e      *Engine
	db     *db.DB
	ev     *events.Broker
	cancel context.CancelFunc
}

func newFixture(t *testing.T, workers int) *fixture {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(context.Background(), filepath.Join(dir, "easybackup.db"), quiet)
	if err != nil {
		t.Fatal(err)
	}
	ev := events.New()
	sec := &logging.Secrets{}
	sec.Add("repo-pass-123")
	e := New(d, ev, sec, quiet, Options{Workers: workers, LogDir: filepath.Join(dir, "logs", "runs")})
	ctx, cancel := context.WithCancel(context.Background())
	if err := e.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); e.Wait(); d.Close() })
	return &fixture{e: e, db: d, ev: ev, cancel: cancel}
}

func waitStatus(t *testing.T, e *Engine, id string, want ...string) *Record {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, err := e.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if r.Status == w {
				return r
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	r, _ := e.Get(context.Background(), id)
	t.Fatalf("run %s: status %s, want %v", id, r.Status, want)
	return nil
}

func TestRunLifecycleAndLog(t *testing.T) {
	f := newFixture(t, 1)
	ctx := context.Background()
	sub, unsub := f.ev.Subscribe()
	defer unsub()
	id, err := f.e.Enqueue(ctx, Job{Kind: KindSelftest, Trigger: TriggerManual, RepositoryID: "r1", Op: func(ctx context.Context, r *Run) Result {
		r.Logf("restic: wrong password for repo-pass-123")
		r.Progress(map[string]any{"step": "backup"})
		return Result{SnapshotID: "abc", Summary: map[string]int{"files": 1}}
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := waitStatus(t, f.e, id, StatusSuccess)
	if r.SnapshotID != "abc" || string(r.Summary) != `{"files":1}` || r.StartedAt == nil || r.FinishedAt == nil || r.RepositoryID != "r1" {
		t.Fatalf("%+v", r)
	}
	// 日志里的凭据已脱敏
	b, err := os.ReadFile(f.e.LogPath(id))
	if err != nil || strings.Contains(string(b), "repo-pass-123") || !strings.Contains(string(b), "selftest started (manual)") || !strings.Contains(string(b), "success") {
		t.Fatalf("log %q %v", b, err)
	}
	// 推送：排队、开始、进度，最后是结束时的 run.updated
	var types []string
	timeout := time.After(2 * time.Second)
	for done := false; !done; {
		select {
		case ev := <-sub:
			types = append(types, ev.Type)
			if rec, ok := ev.Data.(*Record); ok && rec.Status == StatusSuccess {
				done = true
			}
		case <-timeout:
			t.Fatalf("events %v", types)
		}
	}
	if types[0] != events.RunUpdated || !containsStr(types, events.RunProgress) {
		t.Fatalf("events %v", types)
	}
}

func TestFailureCancelAndPanic(t *testing.T) {
	f := newFixture(t, 2)
	ctx := context.Background()
	failed, _ := f.e.Enqueue(ctx, Job{Kind: KindCheck, Trigger: TriggerManual, Op: func(context.Context, *Run) Result {
		return Result{Err: errors.New("restic exited with code 1: Fatal: repo-pass-123 is wrong")}
	}})
	r := waitStatus(t, f.e, failed, StatusFailed)
	if !strings.Contains(r.Error, "Fatal") || strings.Contains(r.Error, "repo-pass-123") {
		t.Fatalf("error %q", r.Error)
	}

	panicked, _ := f.e.Enqueue(ctx, Job{Kind: KindCheck, Trigger: TriggerManual, Op: func(context.Context, *Run) Result { panic("boom") }})
	if r := waitStatus(t, f.e, panicked, StatusFailed); !strings.Contains(r.Error, "boom") {
		t.Fatalf("panic %q", r.Error)
	}

	started := make(chan struct{})
	running, _ := f.e.Enqueue(ctx, Job{Kind: KindBackup, Trigger: TriggerManual, Op: func(ctx context.Context, _ *Run) Result {
		close(started)
		<-ctx.Done()
		return Result{Err: ctx.Err()}
	}})
	<-started
	if err := f.e.Cancel(ctx, running); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, f.e, running, StatusCancelled)
	if err := f.e.Cancel(ctx, running); err == nil {
		t.Fatal("cancelling a finished run should fail")
	}
	if err := f.e.Cancel(ctx, "no-such-run"); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("unknown run: %v", err)
	}
}

// 同一个仓库同一时间只运行一个操作；排队中的可以直接取消
func TestRepositoryLock(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	var concurrent, peak atomic.Int32
	release := make(chan struct{})
	op := func(context.Context, *Run) Result {
		n := concurrent.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		<-release
		concurrent.Add(-1)
		return Result{}
	}
	a, _ := f.e.Enqueue(ctx, Job{Kind: KindCheck, Trigger: TriggerManual, Locks: []string{"repo:r1"}, Op: op})
	b, _ := f.e.Enqueue(ctx, Job{Kind: KindPrune, Trigger: TriggerManual, Locks: []string{"repo:r1"}, Op: op})
	c, _ := f.e.Enqueue(ctx, Job{Kind: KindCheck, Trigger: TriggerManual, Locks: []string{"repo:r2"}, Op: op})
	waitStatus(t, f.e, a, StatusRunning)
	waitStatus(t, f.e, c, StatusRunning)
	time.Sleep(100 * time.Millisecond)
	if r, _ := f.e.Get(ctx, b); r.Status != StatusQueued {
		t.Fatalf("b should wait for the repository lock, got %s", r.Status)
	}
	d, _ := f.e.Enqueue(ctx, Job{Kind: KindCheck, Trigger: TriggerManual, Locks: []string{"repo:r1"}, Op: op})
	if err := f.e.Cancel(ctx, d); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, f.e, d, StatusCancelled)
	close(release)
	for _, id := range []string{a, b, c} {
		waitStatus(t, f.e, id, StatusSuccess)
	}
	if peak.Load() > 2 {
		t.Fatalf("peak concurrency %d", peak.Load())
	}
	list, err := f.e.List(ctx, Filter{Kind: KindCheck})
	if err != nil || len(list) != 3 {
		t.Fatalf("list %d %v", len(list), err)
	}
}

// 服务停止：运行中的操作收到取消，记为已中断；重启后遗留的记录也是已中断（docs/03 §5.3）
func TestInterruptedOnStopAndRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "easybackup.db")
	d, err := db.Open(context.Background(), path, quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	e := New(d, events.New(), &logging.Secrets{}, quiet, Options{LogDir: filepath.Join(dir, "logs")})
	ctx, cancel := context.WithCancel(context.Background())
	if err := e.Start(ctx); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	running, _ := e.Enqueue(context.Background(), Job{Kind: KindBackup, Trigger: TriggerSchedule, Op: func(ctx context.Context, _ *Run) Result {
		close(started)
		<-ctx.Done()
		return Result{Err: ctx.Err()}
	}})
	<-started
	queued, _ := e.Enqueue(context.Background(), Job{Kind: KindBackup, Trigger: TriggerSchedule, Op: func(context.Context, *Run) Result { return Result{} }})
	cancel()
	e.Wait()
	if r, _ := e.Get(context.Background(), running); r.Status != StatusInterrupted {
		t.Fatalf("running: %s", r.Status)
	}
	// 停止时排队中的不再执行，记为已中断
	if r, _ := e.Get(context.Background(), queued); r.Status != StatusInterrupted || r.Error == "" {
		t.Fatalf("queued at stop: %+v", r)
	}

	// 进程被强制结束时数据库里会留下 queued、running 的记录：用一个没启动的引擎造一条，下次启动时处理
	leftover, _ := New(d, events.New(), &logging.Secrets{}, quiet, Options{LogDir: filepath.Join(dir, "logs")}).
		Enqueue(context.Background(), Job{Kind: KindPrune, Trigger: TriggerSchedule})
	e2 := New(d, events.New(), &logging.Secrets{}, quiet, Options{LogDir: filepath.Join(dir, "logs")})
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	if err := e2.Start(ctx2); err != nil {
		t.Fatal(err)
	}
	if r, _ := e2.Get(context.Background(), leftover); r.Status != StatusInterrupted || r.Error == "" {
		t.Fatalf("leftover: %+v", r)
	}
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
