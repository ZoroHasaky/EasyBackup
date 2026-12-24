// Package engine 执行耗时的操作（备份、恢复、清理、校验、自检）：运行记录、队列和工作协程、
// 仓库锁、每次运行的日志文件、进度和状态的实时推送（docs/03 §5、§11）。
//
// 全局一个队列，固定数量的工作协程（全局并发上限）。每个操作带一组锁：同一个仓库同一时间只运行一个操作，
// 带 OAuth 令牌的存储同一时间只运行一个操作，一个任务的各个目标依次执行。Unique 相同的操作不重叠：
// 一个任务已经在排队或运行时，再次触发直接拒绝。恢复排到队列最前面（docs/03 §5.2）。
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
	KindScrub    = "scrub"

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

// ErrDuplicate 表示 Unique 相同的操作已经在排队或运行（docs/03 §5.2：任务不重叠）。
var ErrDuplicate = errors.New("an operation with the same key is already queued or running")

// Result 是一个操作的结果。Status 为空时按 Err 判断：nil 是成功，ctx 已结束时是已取消（服务停止时是已中断），其余是失败。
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
	// Unique 不为空时，同一个 Unique 同一时间只能有一批操作在排队或运行，例如 "plan:<id>"
	Unique string
	// Priority 为 true 时排到队列最前面（恢复，docs/03 §5.2）
	Priority bool
	Op       Op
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
	data["kind"] = r.Kind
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

	// enqueueMu 让“检查 Unique、写运行记录、放进队列”成为一步，两次同时触发不会都通过检查
	enqueueMu sync.Mutex
	mu        sync.Mutex
	queue     []*queued
	running   map[string]*queued
	locks     map[string]bool
	cancels   map[string]context.CancelFunc
	wake      chan struct{}
	// limit 是全局并发上限，可以在运行中修改（系统设置）；工作协程固定 MaxWorkers 个，运行中的数量不超过 limit
	limit int
	wg    sync.WaitGroup
	ctx   context.Context

	// OnFinish 在一条记录结束（成功、失败、取消、中断）并写入数据库后调用，在 Start 之前设置。
	// 通知用它（docs/03 §10.2）。调用时不持有引擎的锁，可以读运行记录
	OnFinish func(r *Record)
}

type queued struct {
	id  string
	job Job
}

// Options 是引擎的设置。
type Options struct {
	// Workers 是全局并发上限，默认 1，最大 MaxWorkers（docs/03 §5.2）
	Workers int
	// LogDir 是运行日志的目录（data/logs/runs）
	LogDir string
}

// SettingConcurrency 是 settings 表里全局并发上限的键（docs/03 §11）。
const SettingConcurrency = "run.concurrency"

// MaxWorkers 是全局并发上限的最大值。
const MaxWorkers = 8

func New(d *db.DB, ev *events.Broker, sec *logging.Secrets, log *slog.Logger, o Options) *Engine {
	o.Workers = clampWorkers(o.Workers)
	return &Engine{
		db: d, events: ev, secrets: sec, log: log, logDir: o.LogDir, now: time.Now,
		locks: map[string]bool{}, running: map[string]*queued{}, cancels: map[string]context.CancelFunc{}, wake: make(chan struct{}, 1), limit: o.Workers,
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
	for range MaxWorkers {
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
	ids, err := e.EnqueueAll(ctx, []Job{j})
	if err != nil {
		return "", err
	}
	return ids[0], nil
}

// EnqueueAll 把一批操作按顺序放进队列（一次任务运行的各个目标）。批里任一操作的 Unique
// 已经有操作在排队或运行时，整批都不放，返回 ErrDuplicate。
func (e *Engine) EnqueueAll(ctx context.Context, jobs []Job) ([]string, error) {
	e.enqueueMu.Lock()
	defer e.enqueueMu.Unlock()
	for _, j := range jobs {
		if j.Unique != "" && e.Active(j.Unique) {
			return nil, ErrDuplicate
		}
	}
	ids := make([]string, len(jobs))
	now := e.now().UnixMilli()
	for i, j := range jobs {
		id := uuid.NewString()
		err := e.db.Queries().CreateRun(ctx, store.CreateRunParams{
			ID: id, Kind: j.Kind, Trigger: j.Trigger, PlanID: nullStr(j.PlanID), RepositoryID: nullStr(j.RepositoryID),
			GroupID: nullStr(j.GroupID), QueuedAt: now + int64(i), LogFile: id + ".log",
		})
		if err != nil {
			return nil, err
		}
		ids[i] = id
	}
	e.mu.Lock()
	var front []*queued
	for i, j := range jobs {
		q := &queued{id: ids[i], job: j}
		if j.Priority {
			front = append(front, q)
		} else {
			e.queue = append(e.queue, q)
		}
	}
	if len(front) > 0 {
		e.queue = append(front, e.queue...)
	}
	e.mu.Unlock()
	for _, id := range ids {
		e.publish(ctx, id)
	}
	e.signal()
	return ids, nil
}

// Active 返回 Unique 为 key 的操作是否在排队或运行。
func (e *Engine) Active(key string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, q := range e.queue {
		if q.job.Unique == key {
			return true
		}
	}
	for _, q := range e.running {
		if q.job.Unique == key {
			return true
		}
	}
	return false
}

// TryLock 不经过队列直接拿锁，给几秒就完成的同步操作用（锁定、删除快照）。拿不到时返回 false。
func (e *Engine) TryLock(locks ...string) (release func(), ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, l := range locks {
		if e.locks[l] {
			return nil, false
		}
	}
	for _, l := range locks {
		e.locks[l] = true
	}
	return func() {
		e.mu.Lock()
		for _, l := range locks {
			delete(e.locks, l)
		}
		e.mu.Unlock()
		e.signal()
	}, true
}

// Lock 等到能拿到这些锁为止（每半秒试一次），给后台的、不进队列的读操作用（刷新统计）。ctx 结束时返回 false。
// 不进队列，所以不占并发上限，也不出现在运行记录里；带令牌的存储由存储锁保证 rclone 不同时刷新令牌（docs/03 §2.3）。
func (e *Engine) Lock(ctx context.Context, locks ...string) (release func(), ok bool) {
	for {
		if release, ok := e.TryLock(locks...); ok {
			return release, true
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(500 * time.Millisecond):
		}
	}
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

func clampWorkers(n int) int {
	return max(1, min(n, MaxWorkers))
}

// SetConcurrency 修改全局并发上限。调低时已经在运行的操作不受影响，运行中的数量降下来之后才开始新的。
func (e *Engine) SetConcurrency(n int) {
	e.mu.Lock()
	e.limit = clampWorkers(n)
	e.mu.Unlock()
	e.signal()
}

// Concurrency 返回全局并发上限。
func (e *Engine) Concurrency() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.limit
}

// next 取出队列里第一个锁都拿得到的操作（先进先出），并拿上它的锁。没有，或已经到了并发上限时返回 nil。
func (e *Engine) next() *queued {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.running) >= e.limit {
		return nil
	}
	// 同一个 Unique 的操作依次执行：前面的还在运行或还没开始时，后面的不能开始（任务的各个目标依次执行）
	waiting := map[string]bool{}
	for _, q := range e.running {
		if q.job.Unique != "" {
			waiting[q.job.Unique] = true
		}
	}
	for i, q := range e.queue {
		if q.job.Unique != "" && waiting[q.job.Unique] {
			continue
		}
		free := true
		for _, l := range q.job.Locks {
			if e.locks[l] {
				free = false
				break
			}
		}
		if !free {
			if q.job.Unique != "" {
				waiting[q.job.Unique] = true
			}
			continue
		}
		for _, l := range q.job.Locks {
			e.locks[l] = true
		}
		e.queue = append(e.queue[:i], e.queue[i+1:]...)
		e.running[q.id] = q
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
			// 队列里可能还有能开始的操作，叫醒另一个空闲的工作协程
			e.signal()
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
		delete(e.running, q.id)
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
		// restic 被取消时返回的是 restic.ErrCanceled，不是 context.Canceled，按 ctx 是否结束判断
		canceled := errors.Is(res.Err, context.Canceled) || ctx.Err() != nil
		switch {
		case res.Err == nil:
			res.Status = StatusSuccess
		case canceled && e.ctx.Err() != nil:
			// 服务停止造成的中断，不是用户取消（docs/03 §1.3）
			res.Status = StatusInterrupted
		case canceled:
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
	if e.OnFinish != nil {
		if r, err := e.Get(ctx, id); err == nil {
			e.OnFinish(r)
		}
	}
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

// ToRecord 把数据库里的一行变成运行记录（别的包按自己的条件查询运行记录时用）。
func ToRecord(r store.Run) *Record { return toRecord(r) }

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

// Group 返回一次任务运行的各条记录，按入队顺序。
func (e *Engine) Group(ctx context.Context, groupID string) ([]*Record, error) {
	rows, err := e.db.Queries().ListGroupRuns(ctx, nullStr(groupID))
	if err != nil {
		return nil, err
	}
	out := make([]*Record, len(rows))
	for i, r := range rows {
		out[i] = toRecord(r)
	}
	return out, nil
}

// 一次任务运行的整体结果（docs/03 §4.2），比单条记录多一个 partial（部分成功）。
const GroupPartial = "partial"

// GroupStatus 由各目标的状态得出整体结果：有运行中的是运行中，其次是排队中；全部成功是成功，
// 成功但有警告是有警告；有成功也有失败是部分成功；没有成功的，全部已取消或全部已中断时是这两种，否则是失败。
func GroupStatus(runs []*Record) string {
	if len(runs) == 0 {
		return ""
	}
	n := map[string]int{}
	for _, r := range runs {
		n[r.Status]++
	}
	switch {
	case n[StatusRunning] > 0:
		return StatusRunning
	case n[StatusQueued] > 0:
		return StatusQueued
	case n[StatusSuccess] == len(runs):
		return StatusSuccess
	case n[StatusSuccess]+n[StatusWarning] == len(runs):
		return StatusWarning
	case n[StatusSuccess]+n[StatusWarning] > 0:
		return GroupPartial
	case n[StatusCancelled] == len(runs):
		return StatusCancelled
	case n[StatusInterrupted] == len(runs):
		return StatusInterrupted
	}
	return StatusFailed
}

// CancelGroup 取消一次任务运行里还在排队或运行的各条记录。没有可以取消的时返回 409。
func (e *Engine) CancelGroup(ctx context.Context, groupID string) error {
	runs, err := e.Group(ctx, groupID)
	if err != nil {
		return err
	}
	cancelled := false
	for _, r := range runs {
		if r.Status == StatusQueued || r.Status == StatusRunning {
			if err := e.Cancel(ctx, r.ID); err == nil {
				cancelled = true
			}
		}
	}
	if !cancelled {
		return apierr.Conflict("nothing in this group is queued or running")
	}
	return nil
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

// ListActive 返回排队中和运行中的记录，按排队时间。
func (e *Engine) ListActive(ctx context.Context) ([]*Record, error) {
	rows, err := e.db.Queries().ListActiveRuns(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*Record, len(rows))
	for i, r := range rows {
		out[i] = toRecord(r)
	}
	return out, nil
}

// SettingLogRetentionDays 是 settings 表里运行日志保留天数的键，默认 DefaultLogRetentionDays（docs/03 §11）。
const SettingLogRetentionDays = "run.logRetentionDays"

const DefaultLogRetentionDays = 30

// Cleanup 删除结束时间早于 days 天前的运行记录和它们的日志文件（docs/03 §11），返回删除的条数。
func (e *Engine) Cleanup(ctx context.Context, days int) (int, error) {
	if days <= 0 {
		days = DefaultLogRetentionDays
	}
	before := e.now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
	rows, err := e.db.Queries().ListOldRuns(ctx, sql.NullInt64{Int64: before, Valid: true})
	if err != nil {
		return 0, err
	}
	for _, r := range rows {
		if r.LogFile != "" {
			if err := os.Remove(filepath.Join(e.logDir, filepath.Base(r.LogFile))); err != nil && !errors.Is(err, os.ErrNotExist) {
				e.log.Warn("remove run log", "file", r.LogFile, "err", err)
			}
		}
		if err := e.db.Queries().DeleteRun(ctx, r.ID); err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}

// RunCleanup 每天清理一次过期的运行记录，直到 ctx 结束。days 每次调用时读取，系统设置改了立即生效。
func (e *Engine) RunCleanup(ctx context.Context, days func(context.Context) int) {
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		if n, err := e.Cleanup(ctx, days(ctx)); err != nil {
			e.log.Warn("clean up old runs", "err", err)
		} else if n > 0 {
			e.log.Info("old runs and their logs removed", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// LogPath 返回运行日志文件的路径。文件名固定是运行 ID，id 已由调用方确认是合法的 UUID。
func (e *Engine) LogPath(id string) string {
	return filepath.Join(e.logDir, filepath.Base(strings.TrimSpace(id))+".log")
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
