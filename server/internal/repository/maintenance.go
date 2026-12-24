package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"easybackup/internal/apierr"
	"easybackup/internal/db/store"
	"easybackup/internal/engine"
	"easybackup/internal/events"
	"easybackup/internal/restic"
	"easybackup/internal/sysinfo"
)

// 恢复的目标（docs/03 §6）
const (
	RestoreNew      = "new"      // 恢复到 /restore 下的新目录（默认）
	RestoreOriginal = "original" // 恢复到原位置，覆盖 /sources 下现有的文件
)

// 检查结果（last_check_status）
const (
	CheckOK     = "ok"
	CheckFailed = "failed"
)

var ErrSourcesReadOnly = apierr.New(http.StatusConflict, "sources_read_only",
	"the source directories are mounted read-only; remount them writable to restore to the original location")

// Roots 是源目录和恢复目录的根（容器里的 /sources、/restore）。
type Roots struct {
	Source  string
	Restore string
}

// SetRoots 设置源目录和恢复目录的根，恢复时用。
func (s *Service) SetRoots(r Roots) { s.roots = r }

// RestorePlan 是恢复对话框要显示的内容：快照的大小、恢复到新目录时的路径、目标所在卷的可用空间（docs/03 §6）。
type RestorePlan struct {
	Snapshot    Snapshot
	TotalSize   int64
	NewTarget   string
	RestoreFree int64
	// SourcesWritable 是源目录是否可写（恢复到原位置要求可写）
	SourcesWritable bool
	SourceFree      int64
}

// restoreDirName 是恢复到新目录时的目录名：<任务名>-<快照时间>-<快照短 ID>（docs/03 §6）。
func restoreDirName(planName string, sn Snapshot) string {
	name := safeName(planName)
	if planName == "" {
		name = "snapshot"
	}
	return fmt.Sprintf("%s-%s-%s", name, sn.Time.Local().Format("20060102-150405"), sn.ShortID)
}

// PrepareRestore 返回恢复对话框要显示的内容。planName 是快照所属任务的名称（没有时为空）。
func (s *Service) PrepareRestore(ctx context.Context, repoID, snapshotID, planName string) (*RestorePlan, error) {
	if err := s.snapshotExists(ctx, repoID, snapshotID); err != nil {
		return nil, err
	}
	row, err := s.db.Queries().GetSnapshot(ctx, store.GetSnapshotParams{RepositoryID: repoID, SnapshotID: snapshotID})
	if err != nil {
		return nil, err
	}
	sn := decodeSnapshot(row)
	p := &RestorePlan{
		Snapshot: sn, NewTarget: path.Join(filepath.ToSlash(s.roots.Restore), restoreDirName(planName, sn)),
		RestoreFree: sysinfo.Free(s.roots.Restore), SourceFree: sysinfo.Free(s.roots.Source),
		SourcesWritable: s.sourcesWritable(sn.Paths),
	}
	if sn.Summary != nil {
		p.TotalSize = sn.Summary.TotalBytesProcessed
	}
	return p, nil
}

// sourcesWritable 看快照里的各个路径现在是否可以写入：路径还在、所在文件系统不是只读挂载。
// 路径已经不存在时看它的上一级。
func (s *Service) sourcesWritable(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		dir := filepath.FromSlash(p)
		for {
			if _, err := os.Stat(dir); err == nil {
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				return false
			}
			dir = parent
		}
		if sysinfo.ReadOnly(dir) || !sysinfo.Writable(dir) {
			return false
		}
	}
	return true
}

// RestoreRequest 是一次恢复的参数。
type RestoreRequest struct {
	RepositoryID string
	SnapshotID   string
	PlanID       string
	PlanName     string
	// Target 是 RestoreNew 或 RestoreOriginal，服务端决定实际路径，不接受任意路径（docs/03 §6）
	Target string
	Verify bool
	// Include 只恢复快照里的这些文件（源文件检查发现的疑似损坏的文件，docs/05 §14.5），只能恢复到新目录
	Include []string
}

// RestoreSummary 是恢复的汇总，保存在运行记录的 summary 里。
type RestoreSummary struct {
	Restore    *restic.RestoreSummary `json:"restore,omitempty"`
	Target     string                 `json:"target"`
	Mode       string                 `json:"mode"`
	SnapshotID string                 `json:"snapshotId"`
	Verified   bool                   `json:"verified,omitempty"`
	// Files 是只恢复的那些文件
	Files []string `json:"files,omitempty"`
}

// maxIncludeFiles 是只恢复几个文件时的文件数上限（restic 的 --include 都在命令行上）。
const maxIncludeFiles = 200

// StartRestore 把恢复放进队列，排在最前面（docs/03 §5.2），返回运行 ID。
func (s *Service) StartRestore(ctx context.Context, req RestoreRequest) (string, error) {
	if err := s.snapshotExists(ctx, req.RepositoryID, req.SnapshotID); err != nil {
		return "", err
	}
	if len(req.Include) > maxIncludeFiles {
		return "", apierr.BadRequest(fmt.Sprintf("at most %d files can be restored this way; restore the whole snapshot instead", maxIncludeFiles)).WithDetails(map[string]any{"field": "files"})
	}
	for _, f := range req.Include {
		// 快照里的绝对路径；restic 的 --include 是匹配规则，带通配符的会匹配到别的文件
		if !strings.HasPrefix(f, "/") || strings.ContainsAny(f, "*?[\\") || strings.Contains(f, "/../") || strings.HasSuffix(f, "/..") {
			return "", apierr.BadRequest("invalid file path: " + f).WithDetails(map[string]any{"field": "files"})
		}
	}
	if len(req.Include) > 0 && req.Target != RestoreNew && req.Target != "" {
		return "", apierr.BadRequest("selected files can only be restored to a new directory").WithDetails(map[string]any{"field": "target"})
	}
	row, err := s.db.Queries().GetSnapshot(ctx, store.GetSnapshotParams{RepositoryID: req.RepositoryID, SnapshotID: req.SnapshotID})
	if err != nil {
		return "", err
	}
	sn := decodeSnapshot(row)
	var target string
	switch req.Target {
	case RestoreNew, "":
		req.Target = RestoreNew
		target = filepath.Join(s.roots.Restore, restoreDirName(req.PlanName, sn))
		if _, err := os.Stat(target); err == nil {
			// 同一个快照恢复过一次：加上时刻，不覆盖上一次恢复出来的
			target += "-" + s.now().Format("150405")
		}
	case RestoreOriginal:
		if !s.sourcesWritable(sn.Paths) {
			return "", ErrSourcesReadOnly
		}
		// 快照里记录的是容器里的绝对路径，恢复到 / 就回到原来的位置
		target = string(filepath.Separator)
		if vol := filepath.VolumeName(s.roots.Source); vol != "" {
			target = vol + string(filepath.Separator)
		}
	default:
		return "", apierr.BadRequest("target must be new or original").WithDetails(map[string]any{"field": "target"})
	}
	locks, err := s.LocksOf(ctx, req.RepositoryID)
	if err != nil {
		return "", err
	}
	return s.engine.Enqueue(ctx, engine.Job{
		Kind: engine.KindRestore, Trigger: engine.TriggerManual, PlanID: sn.PlanID, RepositoryID: req.RepositoryID,
		Locks: locks, Priority: true,
		Op: func(ctx context.Context, run *engine.Run) engine.Result {
			return s.restore(ctx, run, req, target)
		},
	})
}

func (s *Service) runner(run *engine.Run) *restic.Runner {
	return &restic.Runner{Path: s.storages.Runner().Path, Stderr: func(line string) { run.Logf("%s", line) }}
}

func (s *Service) restore(ctx context.Context, run *engine.Run, req RestoreRequest, target string) engine.Result {
	c, err := s.Open(ctx, req.RepositoryID, s.runner(run))
	if err != nil {
		return engine.Result{Err: err}
	}
	defer c.Close()
	sum := &RestoreSummary{Target: filepath.ToSlash(target), Mode: req.Target, SnapshotID: req.SnapshotID, Verified: req.Verify, Files: req.Include}
	run.Logf("restore snapshot %s from %s to %s (verify %v, %d selected files)", req.SnapshotID, c.Repo.Name, target, req.Verify, len(req.Include))
	if req.Target == RestoreNew {
		if err := os.MkdirAll(target, 0o750); err != nil {
			return engine.Result{Summary: sum, Err: err}
		}
	}
	err = c.Session.Repo.RetryLocked(ctx, run.Logf, func() error {
		r, err := c.Session.Repo.Restore(ctx, restic.RestoreRequest{
			SnapshotID: req.SnapshotID, Target: target, Verify: req.Verify, Include: req.Include,
			Progress: func(st restic.RestoreStatus) {
				run.Progress(map[string]any{
					"repositoryId": req.RepositoryID, "percent": st.PercentDone, "filesDone": st.FilesRestored + st.FilesSkipped,
					"totalFiles": st.TotalFiles, "bytesDone": st.BytesRestored + st.BytesSkipped, "totalBytes": st.TotalBytes,
					"secondsElapsed": st.SecondsElapsed,
				})
			},
		})
		sum.Restore = r
		return err
	})
	if err != nil {
		return engine.Result{Summary: sum, Err: err}
	}
	if sum.Restore != nil {
		run.Logf("restored %d files, %d bytes (%d files unchanged and skipped)", sum.Restore.FilesRestored, sum.Restore.BytesRestored, sum.Restore.FilesSkipped)
	}
	return engine.Result{SnapshotID: req.SnapshotID, Summary: sum}
}

// ---- 下载（docs/03 §6.1） ----

// DownloadRequest 是下载一个快照的参数。
type DownloadRequest struct {
	RepositoryID string
	SnapshotID   string
	PlanName     string
	// Format 是 restic.ArchiveZip 或 restic.ArchiveTar
	Format string
	// CheckOnly 只检查能不能开始（快照存在、仓库空闲），不连接仓库、不调用 start
	CheckOnly bool
}

// downloadLockWait 是下载前等仓库锁的时间，超过后返回 ErrBusy。
const downloadLockWait = 15 * time.Second

// Download 把快照打成压缩包写到 w，边从仓库读取边写，不在本机落盘。不进队列：直接拿仓库锁，
// 下载期间这个仓库的备份、清理等操作排队等待；仓库正在运行别的操作、等 downloadLockWait 还拿不到时返回 ErrBusy。
// start 在开始读取前调用一次，参数是下载的文件名，调用方在这时写响应头。
func (s *Service) Download(ctx context.Context, req DownloadRequest, start func(filename string), w io.Writer) error {
	if req.Format != restic.ArchiveZip && req.Format != restic.ArchiveTar {
		return apierr.BadRequest("format must be zip or tar").WithDetails(map[string]any{"field": "format"})
	}
	if err := s.snapshotExists(ctx, req.RepositoryID, req.SnapshotID); err != nil {
		return err
	}
	row, err := s.db.Queries().GetSnapshot(ctx, store.GetSnapshotParams{RepositoryID: req.RepositoryID, SnapshotID: req.SnapshotID})
	if err != nil {
		return err
	}
	sn := decodeSnapshot(row)
	locks, err := s.LocksOf(ctx, req.RepositoryID)
	if err != nil {
		return err
	}
	// 备份结束后后台还会刷新几秒统计，也拿着仓库锁：等一会儿再判断仓库是否忙
	lockCtx, cancel := context.WithTimeout(ctx, downloadLockWait)
	release, ok := s.engine.Lock(lockCtx, locks...)
	cancel()
	if !ok {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrBusy
	}
	defer release()
	if req.CheckOnly {
		return nil
	}
	c, err := s.Open(ctx, req.RepositoryID, nil)
	if err != nil {
		return err
	}
	defer c.Close()
	// 在 restic 输出第一个字节时才写响应头：restic 连不上仓库、找不到快照时还能返回错误
	lw := &lazyWriter{w: w, start: func() { start(downloadName(req.PlanName, sn, req.Format)) }}
	s.log.Info("snapshot download started", "repository", req.RepositoryID, "snapshot", req.SnapshotID, "format", req.Format)
	err = c.Session.Repo.Dump(ctx, req.SnapshotID, req.Format, lw)
	if err != nil {
		if !lw.started {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return s.unreachable(c.Storage, err)
		}
		s.log.Warn("snapshot download interrupted", "repository", req.RepositoryID, "snapshot", req.SnapshotID, "bytes", lw.n, "err", s.redact(err.Error()))
		return &DownloadInterrupted{Err: err}
	}
	if !lw.started {
		// restic 成功时总会输出压缩包的结尾，这里只是保证响应头一定写出
		lw.start()
	}
	s.log.Info("snapshot download finished", "repository", req.RepositoryID, "snapshot", req.SnapshotID, "bytes", lw.n)
	return nil
}

// DumpFile 把快照里的一个文件原样写到 w（预览源文件检查报告的文件，docs/05 §14.12）。和下载一样不进队列，
// 拿着仓库锁读取；仓库正在运行别的操作时返回 ErrBusy。start 在第一个字节写出前调用，开始写出后出错返回 *DownloadInterrupted。
func (s *Service) DumpFile(ctx context.Context, repoID, snapshotID, file string, start func(), w io.Writer) error {
	if err := s.snapshotExists(ctx, repoID, snapshotID); err != nil {
		return err
	}
	locks, err := s.LocksOf(ctx, repoID)
	if err != nil {
		return err
	}
	lockCtx, cancel := context.WithTimeout(ctx, downloadLockWait)
	release, ok := s.engine.Lock(lockCtx, locks...)
	cancel()
	if !ok {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrBusy
	}
	defer release()
	c, err := s.Open(ctx, repoID, nil)
	if err != nil {
		return err
	}
	defer c.Close()
	lw := &lazyWriter{w: w, start: start}
	if err := c.Session.Repo.DumpFile(ctx, snapshotID, file, lw); err != nil {
		if !lw.started {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return s.unreachable(c.Storage, err)
		}
		return &DownloadInterrupted{Err: err}
	}
	if !lw.started {
		lw.start()
	}
	return nil
}

// Roots 返回源目录和恢复目录的根。
func (s *Service) Roots() Roots { return s.roots }

// DownloadInterrupted 表示已经开始写响应后下载中断了（客户端断开、仓库读取出错），不能再返回错误响应。
type DownloadInterrupted struct{ Err error }

func (e *DownloadInterrupted) Error() string { return "download interrupted: " + e.Err.Error() }
func (e *DownloadInterrupted) Unwrap() error { return e.Err }

// downloadName 是下载的文件名：<任务名>-<快照时间>-<快照短 ID>.zip，任务名保留中文。
func downloadName(planName string, sn Snapshot, format string) string {
	name := strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(planName))
	if name == "" {
		name = "snapshot"
	}
	return fmt.Sprintf("%s-%s-%s.%s", name, sn.Time.Local().Format("20060102-150405"), sn.ShortID, format)
}

// lazyWriter 在第一次写入前调用 start。
type lazyWriter struct {
	w       io.Writer
	start   func()
	started bool
	n       int64
}

func (l *lazyWriter) Write(p []byte) (int, error) {
	if !l.started {
		l.started = true
		l.start()
	}
	n, err := l.w.Write(p)
	l.n += int64(n)
	return n, err
}

// ---- 维护（docs/03 §7） ----

// MaintenanceSummary 是清理、校验、解锁的汇总。
type MaintenanceSummary struct {
	Prune *restic.PruneSummary `json:"prune,omitempty"`
	Check *restic.CheckSummary `json:"check,omitempty"`
	// ReadPercent 是校验时读取数据的比例
	ReadPercent int `json:"readPercent,omitempty"`
	// SizeBefore、SizeAfter 是清理前后仓库占用的空间
	SizeBefore int64 `json:"sizeBefore,omitempty"`
	SizeAfter  int64 `json:"sizeAfter,omitempty"`
}

// StartPrune、StartCheck 把清理、校验放进队列。同一个仓库已经有同类操作在排队或运行时返回 ErrMaintenanceRunning。
func (s *Service) StartPrune(ctx context.Context, id, trigger string) (string, error) {
	return s.startMaintenance(ctx, id, engine.KindPrune, trigger)
}

func (s *Service) StartCheck(ctx context.Context, id, trigger string) (string, error) {
	return s.startMaintenance(ctx, id, engine.KindCheck, trigger)
}

var ErrMaintenanceRunning = apierr.New(http.StatusConflict, "maintenance_running", "this operation is already queued or running for the repository")

func (s *Service) startMaintenance(ctx context.Context, id, kind, trigger string) (string, error) {
	locks, err := s.LocksOf(ctx, id)
	if err != nil {
		return "", err
	}
	runID, err := s.engine.Enqueue(ctx, engine.Job{
		Kind: kind, Trigger: trigger, RepositoryID: id, Locks: locks, Unique: kind + ":" + id,
		Op: func(ctx context.Context, run *engine.Run) engine.Result {
			if kind == engine.KindPrune {
				return s.prune(ctx, run, id)
			}
			return s.check(ctx, run, id)
		},
	})
	if errors.Is(err, engine.ErrDuplicate) {
		return "", ErrMaintenanceRunning
	}
	return runID, err
}

func (s *Service) prune(ctx context.Context, run *engine.Run, id string) engine.Result {
	c, err := s.Open(ctx, id, s.runner(run))
	if err != nil {
		return engine.Result{Err: err}
	}
	defer c.Close()
	sum := &MaintenanceSummary{}
	if c.Repo.Stats != nil {
		sum.SizeBefore = c.Repo.Stats.TotalSize
	}
	run.Logf("prune %s", c.Repo.Name)
	err = c.Session.Repo.RetryLocked(ctx, run.Logf, func() error {
		p, err := c.Session.Repo.Prune(ctx)
		sum.Prune = p
		return err
	})
	bg := context.WithoutCancel(ctx)
	if err != nil {
		return engine.Result{Summary: sum, Err: err}
	}
	if sum.Prune != nil {
		run.Logf("prune removed %d bytes", sum.Prune.Bytes.RemoveTotal)
	}
	if err := s.RefreshSnapshots(bg, c); err != nil {
		run.Logf("refresh snapshots: %v", err)
	}
	s.SaveStats(bg, c.Repo, c.Session)
	if r, err := s.Get(bg, id); err == nil && r.Stats != nil {
		sum.SizeAfter = r.Stats.TotalSize
	}
	return engine.Result{Summary: sum}
}

func (s *Service) check(ctx context.Context, run *engine.Run, id string) engine.Result {
	c, err := s.Open(ctx, id, s.runner(run))
	if err != nil {
		return engine.Result{Err: err}
	}
	defer c.Close()
	sum := &MaintenanceSummary{ReadPercent: c.Repo.CheckReadPercent}
	run.Logf("check %s (read %d%% of the data)", c.Repo.Name, c.Repo.CheckReadPercent)
	err = c.Session.Repo.RetryLocked(ctx, run.Logf, func() error {
		cs, err := c.Session.Repo.Check(ctx, c.Repo.CheckReadPercent)
		sum.Check = cs
		return err
	})
	// 校验的结果记在仓库上，失败时概览页提示（docs/03 §7）。被取消的不算结果
	if ctx.Err() == nil {
		status := CheckOK
		if err != nil || (sum.Check != nil && sum.Check.NumErrors > 0) {
			status = CheckFailed
		}
		bg := context.WithoutCancel(ctx)
		if uerr := s.db.Queries().UpdateRepositoryCheck(bg, store.UpdateRepositoryCheckParams{
			LastCheckAt: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}, LastCheckStatus: status, ID: id,
		}); uerr != nil {
			run.Logf("save check result: %v", uerr)
		}
		s.events.Publish(events.Event{Type: events.RepositoryUpdated, Data: map[string]any{"id": id}})
		s.events.Publish(events.Event{Type: events.AlertUpdated, Data: map[string]any{}})
		if err == nil && status == CheckFailed {
			err = fmt.Errorf("check found %d error(s)", sum.Check.NumErrors)
		}
	}
	return engine.Result{Summary: sum, Err: err}
}

// Unlock 清除过期的锁（restic unlock，不清除还在使用的锁）。同步执行；仓库正在运行别的操作时返回 ErrBusy。
func (s *Service) Unlock(ctx context.Context, id string) error {
	return s.withRepoLock(ctx, id, func(c *Conn) error {
		if err := c.Session.Repo.Unlock(ctx); err != nil {
			return s.unreachable(c.Storage, err)
		}
		s.log.Info("stale repository locks removed", "repository", c.Repo.Name)
		return nil
	})
}

// LoadSchedules 按仓库的清理、校验计划设置定时（docs/03 §5.1）。schedule 是调度器的 Set。
func (s *Service) LoadSchedules(ctx context.Context, schedule func(key, spec string, fn func()) error) error {
	list, err := s.List(ctx)
	if err != nil {
		return err
	}
	s.schedule = schedule
	for _, r := range list {
		s.scheduleRepo(r)
	}
	return nil
}

func (s *Service) scheduleRepo(r *Repo) {
	if s.schedule == nil {
		return
	}
	id := r.ID
	for kind, spec := range map[string]string{engine.KindPrune: r.PruneCron, engine.KindCheck: r.CheckCron} {
		k := kind
		if err := s.schedule(k+":"+id, spec, func() {
			if _, err := s.startMaintenance(context.Background(), id, k, engine.TriggerSchedule); err != nil {
				s.log.Warn("scheduled maintenance not started", "kind", k, "repository", id, "err", err)
			}
		}); err != nil {
			s.log.Error("schedule maintenance", "kind", k, "repository", r.Name, "cron", spec, "err", err)
		}
	}
}

func (s *Service) unscheduleRepo(id string) {
	if s.schedule == nil {
		return
	}
	for _, k := range []string{engine.KindPrune, engine.KindCheck} {
		_ = s.schedule(k+":"+id, "", nil)
	}
}

// NextMaintenance 返回仓库下一次清理、校验的时刻，没有计划时为零值。
func (s *Service) NextMaintenance(id string) (prune, check time.Time) {
	if s.nextRun == nil {
		return
	}
	return s.nextRun(engine.KindPrune + ":" + id), s.nextRun(engine.KindCheck + ":" + id)
}

// SetNextRun 设置查询下一次运行时刻的函数（调度器的 NextRun）。
func (s *Service) SetNextRun(f func(key string) time.Time) { s.nextRun = f }
