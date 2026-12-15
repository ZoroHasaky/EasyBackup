// Package engine 执行耗时的操作（备份、恢复、清理、校验、自检）：运行记录、队列和工作协程、
// 仓库锁、每次运行的日志文件、进度和状态的实时推送（docs/03 §5、§11）。
//
// M1 先做最小的实现：全局一个队列，固定数量的工作协程，同一个仓库同一时间只运行一个操作，
// 带 OAuth 令牌的存储同一时间只运行一个操作。调度器、任务不重叠和恢复插队在 M2-2 补上。
package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/db"
	"easybackup/internal/db/store"
	"easybackup/internal/events"
	"easybackup/internal/logging"
)

// 运行的类型、触发方式和状态（docs/03 §11）
const (
	KindBackup   = "backup"
	KindRestore  = "restore"
	KindPrune    = "prune"
	KindCheck    = "check"
	KindSelftest = "selftest"

	TriggerSchedule = "schedule"
	TriggerManual   = "manual"

	StatusQueued      = "queued"
	StatusRunning     = "running"
	StatusSuccess     = "success"
	StatusWarning     = "warning"
	StatusFailed      = "failed"
	StatusCancelled   = "cancelled"
	StatusInterrupted = "interrupted"
)

// ErrRunNotFound 表示运行记录不存在。
var ErrRunNotFound = apierr.NotFound("run not found")

// Result 是一个操作的结果。Status 为空时按 Err 判断：nil 是成功，context.Canceled 是已取消，其余是失败。
type Result struct {
	Status     string
	SnapshotID string
	Summary    any
	Err        error
}

// Op 是一个操作。ctx 在用户取消或服务停止时结束。
type Op func(ctx context.Context, r *Run) Result

// Job 是放进队列的一个操作。
type Job struct {
	Kind         string
	Trigger      string
	PlanID       string
	RepositoryID string
	GroupID      string
	// Locks 是这个操作要持有的锁，例如 "repo:<id>"、"storage:<id>"。全部能拿到时才开始运行
	Locks []string
	Op    Op
}

// Run 是正在执行的操作，交给 Op 用来写日志和报告进度。
type Run struct {
	ID     string
	Kind   string
	engine *Engine
	logMu  sync.Mutex
	logF   *os.File
}

// Logf 往这次运行的日志文件里写一行（restic 的错误输出、各步骤的起止）。内容经过凭据脱敏。
func (r *Run) Logf(format string, args ...any) {
	r.logMu.Lock()
	defer r.logMu.Unlock()
	if r.logF == nil {
		return
	}
	line := r.engine.secrets.Redact(fmt.Sprintf(format, args...))
	fmt.Fprintf(r.logF, "%s %s\n", r.engine.now().Format("2006-01-02 15:04:05"), line)
}

// Progress 推送进度，每秒最多一次（docs/03 §12）。data 会和运行 ID 一起编码。
func (r *Run) Progress(data map[string]any) {
	data["id"] = r.ID
	r.engine.events.Progress(r.ID, data, false)
}

// Engine 管理队列、工作协程和运行记录。
type Engine struct {
	db      *db.DB
	events  *events.Broker
	secrets *logging.Secrets
	log     *slog.Logger
	logDir  string
	now     func() time.Time

	mu      sync.Mutex
	queue   []*queued
	locks   map[string]bool
	cancels map[string]context.CancelFunc
	wake    chan struct{}
	workers int
	wg      sync.WaitGroup
	ctx     context.Context
}

type queued struct {
	id  string
	job Job
}

// Options 是引擎的设置。
type Options struct {
	// Workers 是全局并发上限，默认 1（docs/03 §5.2）
	Workers int
	// LogDir 是运行日志的目录（data/logs/runs）
	LogDir string
}

func New(d *db.DB, ev *events.Broker, sec *logging.Secrets, log *slog.Logger, o Options) *Engine {
	if o.Workers < 1 {
		o.Workers = 1
	}
	return &Engine{
		db: d, events: ev, secrets: sec, log: log, logDir: o.LogDir, now: time.Now,
		locks: map[string]bool{}, cancels: map[string]context.CancelFunc{}, wake: make(chan struct{}, 1), workers: o.Workers,
	}
}

// Start 把上次遗留的“排队中”“运行中”记录改成“已中断”（docs/03 §5.3），然后启动工作协程，直到 ctx 结束。
func (e *Engine) Start(ctx context.Context) error {
	if err := os.MkdirAll(e.logDir, 0o700); err != nil {
		return fmt.Errorf("create run log dir: %w", err)
	}
	n, err := e.db.Queries().InterruptLeftoverRuns(ctx, store.InterruptLeftoverRunsParams{
		Now: sql.NullInt64{Int64: e.now().UnixMilli(), Valid: true}, Error: "interrupted: the service stopped while this run was queued or running",
	})
	if err != nil {
		return err
	}
	if n > 0 {
		e.log.Warn("runs left over from the previous start marked as interrupted", "count", n)
	}
	e.ctx = ctx
	for i := 0; i < e.workers; i++ {
		e.wg.Add(1)
		go e.worker()
	}
	return nil
}

// Wait 等所有工作协程退出（ctx 结束后，运行中的操作收到取消信号），再把还在排队的记录改成“已中断”（docs/03 §5.3）。
func (e *Engine) Wait() {
	e.wg.Wait()
	e.mu.Lock()
	left := e.queue
	e.queue = nil
	e.mu.Unlock()
	for _, q := range left {
		if err := e.finish(context.Background(), q.id, Result{Status: StatusInterrupted, Err: errors.New("interrupted: the service stopped before this run started")}); err != nil {
			e.log.Warn("mark queued run interrupted", "run", q.id, "err", err)
		}
	}
}

// Enqueue 新建一条“排队中”的运行记录并放进队列，立即返回运行 ID（docs/03 §12：耗时操作只负责放进队列）。
func (e *Engine) Enqueue(ctx context.Context, j Job) (string, error) {
	id := uuid.NewString()
	err := e.db.Queries().CreateRun(ctx, store.CreateRunParams{
		ID: id, Kind: j.Kind, Trigger: j.Trigger, PlanID: nullStr(j.PlanID), RepositoryID: nullStr(j.RepositoryID),
		GroupID: nullStr(j.GroupID), QueuedAt: e.now().UnixMilli(), LogFile: id + ".log",
	})
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	e.queue = append(e.queue, &queued{id: id, job: j})
	e.mu.Unlock()
	e.publish(ctx, id)
	e.signal()
	return id, nil
}

// Cancel 取消一个运行：排队中的直接记为已取消，运行中的通知操作停止（restic 收到中断信号，docs/03 §1.4）。
func (e *Engine) Cancel(ctx context.Context, id string) error {
	e.mu.Lock()
	for i, q := range e.queue {
		if q.id == id {
			e.queue = append(e.queue[:i], e.queue[i+1:]...)
			e.mu.Unlock()
			return e.finish(ctx, id, Result{Status: StatusCancelled, Err: errors.New("cancelled before it started")})
		}
	}
	cancel, ok := e.cancels[id]
	e.mu.Unlock()
	if ok {
		cancel()
		return nil
	}
	if _, err := e.Get(ctx, id); err != nil {
		return err
	}
	return apierr.Conflict("run is not queued or running")
}

func (e *Engine) signal() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// next 取出队列里第一个锁都拿得到的操作（先进先出），并拿上它的锁。没有时返回 nil。
func (e *Engine) next() *queued {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, q := range e.queue {
		free := true
		for _, l := range q.job.Locks {
			if e.locks[l] {
				free = false
				break
			}
		}
		if !free {
			continue
		}
		for _, l := range q.job.Locks {
			e.locks[l] = true
		}
		e.queue = append(e.queue[:i], e.queue[i+1:]...)
		return q
	}
	return nil
}

func (e *Engine) worker() {
	defer e.wg.Done()
	for {
		// 停止时不再取新的操作，排队中的由 Wait 记为已中断
		if e.ctx.Err() != nil {
			return
		}
		if q := e.next(); q != nil {
			e.execute(q)
			continue
		}
		select {
		case <-e.ctx.Done():
			return
		case <-e.wake:
		}
	}
}

func (e *Engine) execute(q *queued) {
	defer func() {
		e.mu.Lock()
		for _, l := range q.job.Locks {
			delete(e.locks, l)
		}
		delete(e.cancels, q.id)
		e.mu.Unlock()
		// 释放的锁可能让别的操作可以开始了，叫醒其他工作协程
		e.signal()
	}()
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.mu.Lock()
	e.cancels[q.id] = cancel
	e.mu.Unlock()

	bg := context.WithoutCancel(ctx)
	if err := e.db.Queries().StartRun(bg, store.StartRunParams{StartedAt: sql.NullInt64{Int64: e.now().UnixMilli(), Valid: true}, ID: q.id}); err != nil {
		e.log.Error("start run", "run", q.id, "err", err)
		return
	}
	e.publish(bg, q.id)
	run := &Run{ID: q.id, Kind: q.job.Kind, engine: e}
	f, err := os.OpenFile(filepath.Join(e.logDir, q.id+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		e.log.Warn("open run log", "run", q.id, "err", err)
	} else {
		run.logF = f
		defer f.Close()
	}
	run.Logf("%s started (%s)", q.job.Kind, q.job.Trigger)

	res := e.safeRun(ctx, q.job.Op, run)
	if res.Status == "" {
		switch {
		case res.Err == nil:
			res.Status = StatusSuccess
		case errors.Is(res.Err, context.Canceled) && e.ctx.Err() != nil:
			// 服务停止造成的中断，不是用户取消（docs/03 §1.3）
			res.Status = StatusInterrupted
		case errors.Is(res.Err, context.Canceled):
			res.Status = StatusCancelled
		default:
			res.Status = StatusFailed
		}
	}
	if res.Err != nil {
		run.Logf("%s: %v", res.Status, res.Err)
	} else {
		run.Logf("%s", res.Status)
	}
	e.events.Progress(q.id, map[string]any{"id": q.id, "done": true}, true)
	if err := e.finish(bg, q.id, res); err != nil {
		e.log.Error("finish run", "run", q.id, "err", err)
	}
}

// safeRun 执行操作，panic 时记为失败，不让一个操作的错误带垮工作协程。
func (e *Engine) safeRun(ctx context.Context, op Op, run *Run) (res Result) {
	defer func() {
		if v := recover(); v != nil {
			e.log.Error("run panicked", "run", run.ID, "panic", v)
			res = Result{Status: StatusFailed, Err: fmt.Errorf("internal error: %v", v)}
		}
	}()
	return op(ctx, run)
}

func (e *Engine) finish(ctx context.Context, id string, res Result) error {
	summary := []byte("{}")
	if res.Summary != nil {
		b, err := json.Marshal(res.Summary)
		if err != nil {
			return err
		}
		summary = b
	}
	msg := ""
	if res.Err != nil {
		msg = e.secrets.Redact(res.Err.Error())
	}
	err := e.db.Queries().FinishRun(ctx, store.FinishRunParams{
		Status: res.Status, FinishedAt: sql.NullInt64{Int64: e.now().UnixMilli(), Valid: true},
		SnapshotID: res.SnapshotID, SummaryJson: string(summary), Error: msg, ID: id,
	})
	if err != nil {
		return err
	}
	e.publish(ctx, id)
	return nil
}

// publish 推送一条 run.updated，内容是运行记录的当前状态。
func (e *Engine) publish(ctx context.Context, id string) {
	r, err := e.Get(ctx, id)
	if err != nil {
		e.log.Warn("publish run", "run", id, "err", err)
		return
	}
	e.events.Publish(events.Event{Type: events.RunUpdated, Data: r})
}

// Record 是一条运行记录。
type Record struct {
	ID           string          `json:"id"`
	Kind         string          `json:"kind"`
	Trigger      string          `json:"trigger"`
	PlanID       string          `json:"planId,omitempty"`
	RepositoryID string          `json:"repositoryId,omitempty"`
	GroupID      string          `json:"groupId,omitempty"`
	Status       string          `json:"status"`
	QueuedAt     time.Time       `json:"queuedAt"`
	StartedAt    *time.Time      `json:"startedAt,omitempty"`
	FinishedAt   *time.Time      `json:"finishedAt,omitempty"`
	SnapshotID   string          `json:"snapshotId,omitempty"`
	Summary      json.RawMessage `json:"summary"`
	Error        string          `json:"error,omitempty"`
}

func toRecord(r store.Run) *Record {
	ms := func(n sql.NullInt64) *time.Time {
		if !n.Valid {
			return nil
		}
		t := time.UnixMilli(n.Int64).UTC()
		return &t
	}
	return &Record{
		ID: r.ID, Kind: r.Kind, Trigger: r.Trigger, PlanID: r.PlanID.String, RepositoryID: r.RepositoryID.String,
		GroupID: r.GroupID.String, Status: r.Status, QueuedAt: time.UnixMilli(r.QueuedAt).UTC(), StartedAt: ms(r.StartedAt),
		FinishedAt: ms(r.FinishedAt), SnapshotID: r.SnapshotID, Summary: json.RawMessage(r.SummaryJson), Error: r.Error,
	}
}

// Get 返回一条运行记录。
func (e *Engine) Get(ctx context.Context, id string) (*Record, error) {
	r, err := e.db.Queries().GetRun(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRunNotFound
	}
	if err != nil {
		return nil, err
	}
	return toRecord(r), nil
}

// Filter 筛选运行记录。Before 不为零时只返回更早排队的记录（分页）。
type Filter struct {
	Kind, Status, RepositoryID, PlanID string
	Before                             time.Time
	Limit                              int
}

// List 按排队时间倒序返回运行记录。
func (e *Engine) List(ctx context.Context, f Filter) ([]*Record, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	var before int64
	if !f.Before.IsZero() {
		before = f.Before.UnixMilli()
	}
	rows, err := e.db.Queries().ListRuns(ctx, store.ListRunsParams{
		Kind: f.Kind, Status: f.Status, RepositoryID: f.RepositoryID, PlanID: f.PlanID, Before: before, Lim: int64(f.Limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]*Record, len(rows))
	for i, r := range rows {
		out[i] = toRecord(r)
	}
	return out, nil
}

// LogPath 返回运行日志文件的路径。文件名固定是运行 ID，id 已由调用方确认是合法的 UUID。
func (e *Engine) LogPath(id string) string {
	return filepath.Join(e.logDir, filepath.Base(strings.TrimSpace(id))+".log")
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
