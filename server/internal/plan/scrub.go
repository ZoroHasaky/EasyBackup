package plan

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/db/store"
	"easybackup/internal/engine"
	"easybackup/internal/repository"
	"easybackup/internal/restic"
	"easybackup/internal/scheduler"
)

// 源文件检查（docs/05 §14）：把源目录完整重读一遍，生成一个临时快照，和这个任务最近一次的正常快照比较，
// 找出大小和修改时间都没变、内容却变了的文件（疑似损坏），以及读不了的文件。

// DefaultScrubCron 是检查的默认计划：每月 1 日 04:00（docs/05 §14.4）。
const DefaultScrubCron = "0 4 1 * *"

// ErrScrubRunning 表示这个任务的检查已经在排队或运行。
var ErrScrubRunning = apierr.New(409, "scrub_running", "a source check of this plan is already queued or running")

// ErrNoBaseline 表示目标仓库里还没有这个任务的快照，没有可以比较的。
var ErrNoBaseline = errors.New("this plan has no snapshot in the repository yet; run a backup first")

// Scrub 是任务的检查设置，保存在 plans.scrub_json。没有设置过时是关闭的。
type Scrub struct {
	Enabled bool   `json:"enabled"`
	Cron    string `json:"cron"`
	// RepositoryID 是在哪个目标上检查，为空时用第一个目标
	RepositoryID string `json:"repositoryId,omitempty"`
}

func parseScrub(raw string) Scrub {
	var s Scrub
	_ = json.Unmarshal([]byte(raw), &s)
	if s.Cron == "" {
		s.Cron = DefaultScrubCron
	}
	return s
}

// scrubTarget 返回检查用的目标仓库：设置里的仓库还是这个任务的目标时用它，否则用第一个目标。
func (p *Plan) scrubTarget() string {
	for _, t := range p.Targets {
		if t.RepositoryID == p.Scrub.RepositoryID {
			return t.RepositoryID
		}
	}
	if len(p.Targets) > 0 {
		return p.Targets[0].RepositoryID
	}
	return ""
}

// ScrubTarget 是检查实际用的目标仓库 ID。
func (p *Plan) ScrubTarget() string { return p.scrubTarget() }

func (s *Service) validateScrub(sc *Scrub, targets []string) error {
	sc.Cron = strings.TrimSpace(sc.Cron)
	if sc.Cron == "" {
		sc.Cron = DefaultScrubCron
	}
	if _, err := scheduler.Parse(sc.Cron); err != nil {
		return apierr.BadRequest("scrub cron: " + err.Error()).WithDetails(map[string]any{"field": "scrub.cron"})
	}
	if sc.RepositoryID != "" && !slices.Contains(targets, sc.RepositoryID) {
		return apierr.BadRequest("the repository of the source check must be one of the plan's targets").WithDetails(map[string]any{"field": "scrub.repositoryId"})
	}
	return nil
}

func scrubKey(planID string) string { return "scrub:" + planID }

// scheduleScrub 按任务的检查设置设置计划。任务停用时检查也不按计划运行。
func (s *Service) scheduleScrub(p *Plan) {
	if !p.Enabled || !p.Scrub.Enabled {
		s.sched.Remove(scrubKey(p.ID))
		return
	}
	id := p.ID
	if err := s.sched.Set(scrubKey(id), p.Scrub.Cron, func() { s.scheduledScrub(id) }); err != nil {
		s.log.Error("schedule source check", "plan", p.Name, "cron", p.Scrub.Cron, "err", err)
	}
}

func (s *Service) scheduledScrub(id string) {
	_, err := s.StartScrub(context.Background(), id, engine.TriggerSchedule)
	switch {
	case errors.Is(err, ErrScrubRunning):
		s.log.Warn("scheduled source check skipped: the previous one has not finished", "plan", id)
	case err != nil:
		s.log.Error("scheduled source check", "plan", id, "err", err)
	}
}

// NextScrub 返回下一次按计划检查的时刻；没有开启时返回零值。
func (s *Service) NextScrub(id string) time.Time { return s.sched.NextRun(scrubKey(id)) }

// StartScrub 把一次检查放进队列，返回运行 ID。不重叠键是 scrub:<任务 ID>，不和备份共用：
// 检查要跑几个小时，这期间到点的备份照常入队，等仓库锁（docs/05 §14.3）。
func (s *Service) StartScrub(ctx context.Context, id, trigger string) (string, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return "", err
	}
	repoID := p.scrubTarget()
	if repoID == "" {
		return "", apierr.BadRequest("this plan has no target repository")
	}
	locks, err := s.repos.LocksOf(ctx, repoID)
	if err != nil {
		return "", err
	}
	runID, err := s.engine.Enqueue(ctx, engine.Job{
		Kind: engine.KindScrub, Trigger: trigger, PlanID: p.ID, RepositoryID: repoID, Locks: locks, Unique: scrubKey(p.ID),
		Op: func(ctx context.Context, run *engine.Run) engine.Result { return s.scrub(ctx, run, p.ID, repoID) },
	})
	if errors.Is(err, engine.ErrDuplicate) {
		return "", ErrScrubRunning
	}
	return runID, err
}

// SuspectFile 是一个疑似损坏的文件：内容变了，大小和修改时间没变。
type SuspectFile struct {
	Path  string    `json:"path"`
	Size  int64     `json:"size"`
	Mtime time.Time `json:"mtime"`
}

// ScrubSummary 是一次检查的汇总，保存在运行记录的 summary 里（docs/05 §14.5）。
type ScrubSummary struct {
	// BaselineID 是比较用的正常快照，疑似损坏的文件在它里面是好的内容；BaselineTime 是它的时间
	BaselineID   string                `json:"baselineId,omitempty"`
	BaselineTime time.Time             `json:"baselineTime,omitzero"`
	Backup       *restic.BackupSummary `json:"backup,omitempty"`
	// Suspects 是疑似损坏的文件，最多 maxSuspects 条；SuspectCount 是总数
	Suspects     []SuspectFile `json:"suspects"`
	SuspectCount int           `json:"suspectCount"`
	// Ignored 是标为“忽略”而没有报告的文件数
	Ignored int `json:"ignored,omitempty"`
	// Changed 是正常修改过的文件数（修改时间或大小变了），只用来说明比较了多少
	Changed int `json:"changed"`
	// FileErrors 是读不了的文件数，Errors 是前几条，Unreadable 是这几条的文件（检查时的大小和修改时间，读不出时为零）
	FileErrors int           `json:"fileErrors,omitempty"`
	Errors     []string      `json:"errors,omitempty"`
	Unreadable []SuspectFile `json:"unreadable,omitempty"`
	// CleanupError 是删除临时快照失败的原因，下一次检查会再清
	CleanupError string `json:"cleanupError,omitempty"`
}

// maxSuspects 是汇总里保留的疑似损坏的文件条数，其余的在运行日志里。
const maxSuspects = 200

// scrubHost 是临时快照的主机名。和正常快照不同，restic 挑上一个快照时不会选中它（docs/05 §14.2）。
func scrubHost(instance string) string { return instance + "#scrub" }

// scrub 执行一次检查（docs/05 §14.3）。
func (s *Service) scrub(ctx context.Context, run *engine.Run, planID, repoID string) engine.Result {
	p, err := s.Get(ctx, planID)
	if err != nil {
		return engine.Result{Err: err}
	}
	paths := make([]string, len(p.Sources))
	for i, src := range p.Sources {
		paths[i] = path.Join(filepath.ToSlash(s.sourceRoot), src)
		if _, err := os.Stat(paths[i]); err != nil {
			return engine.Result{Err: fmt.Errorf("source directory %s: %w", paths[i], err)}
		}
	}
	runner := &restic.Runner{Path: s.repos.Runner().Path, Stderr: func(line string) { run.Logf("%s", line) }}
	c, err := s.repos.Open(ctx, repoID, runner)
	if err != nil {
		return engine.Result{Err: err}
	}
	defer c.Close()
	repo := c.Session.Repo
	instance := s.InstanceName(ctx)
	sum := &ScrubSummary{Suspects: []SuspectFile{}}
	run.Logf("source check of %s on repository %s (%s), sources %s", p.Name, c.Repo.Name, c.Session.URL, strings.Join(paths, ", "))

	// 1. 基准：这个任务在这个仓库里最新的正常快照，直接读仓库，不用缓存
	var base []restic.Snapshot
	err = repo.RetryLocked(ctx, run.Logf, func() error {
		var err error
		base, err = repo.Snapshots(ctx, restic.SnapshotFilter{Tags: []string{restic.PlanTag(p.ID)}, Host: instance})
		return err
	})
	if err != nil {
		return engine.Result{Summary: sum, Err: err}
	}
	if len(base) == 0 {
		return engine.Result{Summary: sum, Err: ErrNoBaseline}
	}
	latest := base[0]
	for _, sn := range base[1:] {
		if sn.Time.After(latest.Time) {
			latest = sn
		}
	}
	sum.BaselineID, sum.BaselineTime = latest.ID, latest.Time
	run.Logf("baseline snapshot %s (%s)", latest.ShortID, latest.Time.Format(time.RFC3339))

	// 2. 清掉上次检查中断后留下的临时快照。删除用不随取消结束的 ctx，临时快照不能留着
	bg := context.WithoutCancel(ctx)
	cleanup := func() error {
		left, err := repo.Snapshots(bg, restic.SnapshotFilter{Tags: []string{restic.ScrubTag(p.ID)}})
		if err != nil || len(left) == 0 {
			return err
		}
		ids := make([]string, len(left))
		for i, sn := range left {
			ids[i] = sn.ID
		}
		run.Logf("removing %d temporary snapshot(s) of the source check", len(ids))
		return repo.RetryLocked(bg, run.Logf, func() error { return repo.Forget(bg, ids, false) })
	}
	if err := cleanup(); err != nil {
		return engine.Result{Summary: sum, Err: fmt.Errorf("remove leftover temporary snapshots: %w", err)}
	}
	defer func() {
		if err := cleanup(); err != nil {
			sum.CleanupError = s.repos.Redact(err.Error())
			run.Logf("remove temporary snapshot: %v", err)
		}
	}()

	// 3. 完整重读源文件
	var backup *restic.BackupSummary
	err = repo.RetryLocked(ctx, run.Logf, func() error {
		var err error
		backup, err = repo.Backup(ctx, restic.BackupRequest{
			Host: scrubHost(instance), Tags: []string{restic.ScrubTag(p.ID)}, Paths: paths, Excludes: p.Excludes, Force: true,
			ExcludeCaches: p.Options.ExcludeCaches, OneFileSystem: p.Options.OneFileSystem, IgnoreInode: p.Options.IgnoreInode,
			Progress: func(st restic.BackupStatus) {
				run.Progress(map[string]any{
					"planId": p.ID, "repositoryId": repoID, "percent": st.PercentDone, "filesDone": st.FilesDone, "totalFiles": st.TotalFiles,
					"bytesDone": st.BytesDone, "totalBytes": st.TotalBytes, "errors": st.ErrorCount, "secondsElapsed": st.SecondsElapsed,
					"secondsRemaining": st.SecondsRemaining, "currentFiles": st.CurrentFiles,
				})
			},
			FileError: func(fe restic.FileError) {
				sum.FileErrors++
				line := fmt.Sprintf("%s: %s", fe.Item, fe.Error.Message)
				run.Logf("warning: %s", line)
				if len(sum.Errors) < maxFileErrors {
					sum.Errors = append(sum.Errors, line)
					uf := SuspectFile{Path: fe.Item}
					if fi, err := os.Lstat(filepath.FromSlash(fe.Item)); err == nil && fi.Mode().IsRegular() {
						uf.Size, uf.Mtime = fi.Size(), fi.ModTime()
					}
					sum.Unreadable = append(sum.Unreadable, uf)
				}
			},
		})
		return err
	})
	sum.Backup = backup
	if err != nil && !(restic.ExitCode(err) == restic.ExitPartial && backup != nil) {
		return engine.Result{Summary: sum, Err: err}
	}
	if backup == nil || backup.SnapshotID == "" {
		return engine.Result{Summary: sum, Err: errors.New("source check finished reading without a snapshot id")}
	}
	run.Logf("read %d files, %d bytes in %.0f s", backup.TotalFilesProcessed, backup.TotalBytesProcessed, backup.TotalDuration)

	// 4. 比较：diff 列出内容变了的文件，再比较两个快照里的大小和修改时间（docs/05 §14.2）
	var changes []restic.Change
	err = repo.RetryLocked(ctx, run.Logf, func() error {
		var err error
		changes, err = repo.Diff(ctx, latest.ID, backup.SnapshotID)
		return err
	})
	if err != nil {
		return engine.Result{Summary: sum, Err: err}
	}
	modified := map[string]bool{}
	for _, ch := range changes {
		if strings.Contains(ch.Modifier, "M") && !strings.HasSuffix(ch.Path, "/") {
			modified[ch.Path] = true
		}
	}
	if len(modified) > 0 {
		before, after := map[string]restic.Node{}, map[string]restic.Node{}
		for _, x := range []struct {
			id  string
			out map[string]restic.Node
		}{{latest.ID, before}, {backup.SnapshotID, after}} {
			err := repo.RetryLocked(ctx, run.Logf, func() error {
				return repo.Nodes(ctx, x.id, modified, func(n restic.Node) {
					if n.Type == "file" {
						x.out[n.Path] = n
					}
				})
			})
			if err != nil {
				return engine.Result{Summary: sum, Err: err}
			}
		}
		ignores, err := s.ignores(ctx, p.ID)
		if err != nil {
			return engine.Result{Summary: sum, Err: err}
		}
		var suspects []SuspectFile
		for pth := range modified {
			a, okA := before[pth]
			b, okB := after[pth]
			if !okA || !okB || a.Size != b.Size || !a.Mtime.Equal(b.Mtime) {
				sum.Changed++
				continue
			}
			if ig, ok := ignores[pth]; ok && ig.Size == b.Size && ig.Mtime.Equal(b.Mtime) {
				sum.Ignored++
				continue
			}
			suspects = append(suspects, SuspectFile{Path: pth, Size: b.Size, Mtime: b.Mtime})
		}
		slices.SortFunc(suspects, func(x, y SuspectFile) int { return strings.Compare(x.Path, y.Path) })
		sum.SuspectCount = len(suspects)
		for i, f := range suspects {
			run.Logf("suspected corruption: %s (size %d, modified %s)", f.Path, f.Size, f.Mtime.Format(time.RFC3339))
			if i < maxSuspects {
				sum.Suspects = append(sum.Suspects, f)
			}
		}
	}
	run.Logf("%d file(s) changed normally, %d suspected corruption, %d ignored, %d unreadable", sum.Changed, sum.SuspectCount, sum.Ignored, sum.FileErrors)
	status := engine.StatusSuccess
	if sum.SuspectCount > 0 || sum.FileErrors > 0 {
		status = engine.StatusWarning
	}
	return engine.Result{Status: status, Summary: sum}
}

// ---- 忽略（docs/05 §14.5） ----

// ScrubIgnore 是一个标为“忽略”的文件：大小和修改时间还是这两个值时不再报告。
type ScrubIgnore struct {
	ID        string
	Path      string
	Size      int64
	Mtime     time.Time
	CreatedAt time.Time
}

func (s *Service) ignores(ctx context.Context, planID string) (map[string]ScrubIgnore, error) {
	list, err := s.ListIgnores(ctx, planID)
	if err != nil {
		return nil, err
	}
	m := make(map[string]ScrubIgnore, len(list))
	for _, ig := range list {
		m[ig.Path] = ig
	}
	return m, nil
}

// ListIgnores 列出任务里标为“忽略”的文件。
func (s *Service) ListIgnores(ctx context.Context, planID string) ([]ScrubIgnore, error) {
	if _, err := s.Get(ctx, planID); err != nil {
		return nil, err
	}
	rows, err := s.db.Queries().ListScrubIgnores(ctx, planID)
	if err != nil {
		return nil, err
	}
	out := make([]ScrubIgnore, 0, len(rows))
	for _, r := range rows {
		mt, _ := time.Parse(time.RFC3339Nano, r.Mtime)
		out = append(out, ScrubIgnore{ID: r.ID, Path: r.Path, Size: r.Size, Mtime: mt, CreatedAt: time.UnixMilli(r.CreatedAt).UTC()})
	}
	return out, nil
}

// AddIgnores 把任务最近一次检查报告的文件标为“忽略”，记下报告时的大小和修改时间。
// 只接受最近一次检查里的文件，元数据由服务端从检查结果里取，不由客户端提供。
func (s *Service) AddIgnores(ctx context.Context, planID string, files []string) ([]ScrubIgnore, error) {
	if _, err := s.Get(ctx, planID); err != nil {
		return nil, err
	}
	last, err := s.LastScrub(ctx, planID)
	if err != nil {
		return nil, err
	}
	reported := map[string]SuspectFile{}
	if last != nil && last.Summary != nil {
		for _, f := range last.Summary.Suspects {
			reported[f.Path] = f
		}
	}
	now := s.now().UnixMilli()
	err = s.db.Tx(ctx, func(q *store.Queries) error {
		for _, f := range files {
			sf, ok := reported[f]
			if !ok {
				return apierr.BadRequest("not reported by the latest source check: " + f).WithDetails(map[string]any{"field": "files"})
			}
			if err := q.UpsertScrubIgnore(ctx, store.UpsertScrubIgnoreParams{
				ID: uuid.NewString(), PlanID: planID, Path: sf.Path, Size: sf.Size, Mtime: sf.Mtime.UTC().Format(time.RFC3339Nano), CreatedAt: now,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.ListIgnores(ctx, planID)
}

// DeleteIgnore 取消忽略，下一次检查时这个文件重新参与比较。
func (s *Service) DeleteIgnore(ctx context.Context, planID, id string) error {
	n, err := s.db.Queries().DeleteScrubIgnore(ctx, store.DeleteScrubIgnoreParams{PlanID: planID, ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return apierr.NotFound("ignored file not found")
	}
	return nil
}

// ---- 最近一次检查的结果 ----

// LastScrubRun 是任务最近一次检查。
type LastScrubRun struct {
	Record  *engine.Record
	Summary *ScrubSummary
}

// reported 是这次检查报告的文件：疑似损坏的和读不了的，值是检查时的大小和修改时间。
func (l *LastScrubRun) reported() map[string]*SuspectFile {
	out := map[string]*SuspectFile{}
	if l == nil || l.Summary == nil {
		return out
	}
	for i := range l.Summary.Unreadable {
		out[l.Summary.Unreadable[i].Path] = &l.Summary.Unreadable[i]
	}
	for i := range l.Summary.Suspects {
		out[l.Summary.Suspects[i].Path] = &l.Summary.Suspects[i]
	}
	return out
}

// reportedPaths 是报告的文件，疑似损坏的在前。
func (l *LastScrubRun) reportedPaths() []string {
	var out []string
	for _, f := range l.Summary.Suspects {
		out = append(out, f.Path)
	}
	for _, f := range l.Summary.Unreadable {
		if !slices.Contains(out, f.Path) {
			out = append(out, f.Path)
		}
	}
	return out
}

func errNotReported(f string) error {
	return apierr.BadRequest("not reported by the latest source check: " + f).WithDetails(map[string]any{"field": "files"})
}

func decodeScrub(r store.Run) *LastScrubRun {
	rec := engine.ToRecord(r)
	out := &LastScrubRun{Record: rec}
	var sum ScrubSummary
	if len(rec.Summary) > 0 && json.Unmarshal(rec.Summary, &sum) == nil {
		out.Summary = &sum
	}
	return out
}

// LastScrub 返回任务最近一次检查，没有检查过时返回 nil。
func (s *Service) LastScrub(ctx context.Context, planID string) (*LastScrubRun, error) {
	r, err := s.db.Queries().LastScrubRun(ctx, sql.NullString{String: planID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeScrub(r), nil
}

// LastScrubs 返回各任务最近一次检查（概览的提示用），按任务 ID。
func (s *Service) LastScrubs(ctx context.Context) (map[string]*LastScrubRun, error) {
	rows, err := s.db.Queries().ListLastScrubRuns(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*LastScrubRun, len(rows))
	for _, r := range rows {
		out[r.PlanID.String] = decodeScrub(r)
	}
	return out, nil
}

// RestoreSuspects 把最近一次检查报告的文件（疑似损坏的、读不了的）从基准快照恢复到 /restore 下的新目录（docs/05 §14.10）。
// files 为空时恢复全部报告的文件（汇总里保留的那些）。返回运行 ID。
func (s *Service) RestoreSuspects(ctx context.Context, planID string, files []string) (string, error) {
	p, err := s.Get(ctx, planID)
	if err != nil {
		return "", err
	}
	last, err := s.LastScrub(ctx, planID)
	if err != nil {
		return "", err
	}
	reported := last.reported()
	if len(reported) == 0 || last.Summary.BaselineID == "" {
		return "", apierr.Conflict("the latest source check reported no suspected or unreadable files")
	}
	if len(files) == 0 {
		files = last.reportedPaths()
	}
	for _, f := range files {
		if _, ok := reported[f]; !ok {
			return "", errNotReported(f)
		}
	}
	return s.repos.StartRestore(ctx, repository.RestoreRequest{
		RepositoryID: last.Record.RepositoryID, SnapshotID: last.Summary.BaselineID, PlanID: p.ID, PlanName: p.Name,
		Target: repository.RestoreNew, Include: files,
	})
}
