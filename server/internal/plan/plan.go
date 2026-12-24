// Package plan 管理备份任务（docs/03 §4）：增删改查、按计划触发、一次运行对各个目标依次备份并应用保留策略。
package plan

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"easybackup/internal/apierr"
	"easybackup/internal/db"
	"easybackup/internal/db/store"
	"easybackup/internal/engine"
	"easybackup/internal/events"
	"easybackup/internal/notify"
	"easybackup/internal/repository"
	"easybackup/internal/restic"
	"easybackup/internal/scheduler"
	"easybackup/internal/sysinfo"
)

// 业务错误码
var (
	ErrNotFound  = apierr.NotFound("plan not found")
	ErrNameTaken = apierr.New(http.StatusConflict, "plan_name_taken", "a plan with this name already exists")
	ErrRunning   = apierr.New(http.StatusConflict, "plan_running", "this plan is already queued or running")
)

// Options 是备份选项（docs/03 §4.1）。
type Options struct {
	ExcludeCaches bool `json:"excludeCaches,omitempty"`
	OneFileSystem bool `json:"oneFileSystem,omitempty"`
	IgnoreInode   bool `json:"ignoreInode,omitempty"`
}

// Retention 是保留策略（docs/03 §4.3），全部为 0 表示不清理。
type Retention struct {
	Last    int `json:"last,omitempty"`
	Hourly  int `json:"hourly,omitempty"`
	Daily   int `json:"daily,omitempty"`
	Weekly  int `json:"weekly,omitempty"`
	Monthly int `json:"monthly,omitempty"`
	Yearly  int `json:"yearly,omitempty"`
}

func (k Retention) restic() restic.Retention {
	return restic.Retention{Last: k.Last, Hourly: k.Hourly, Daily: k.Daily, Weekly: k.Weekly, Monthly: k.Monthly, Yearly: k.Yearly}
}

// Target 是任务的一个目标仓库。
type Target struct {
	RepositoryID   string
	RepositoryName string
}

// Plan 是一个备份任务。
type Plan struct {
	ID        string
	Name      string
	Enabled   bool
	Sources   []string
	Excludes  []string
	Options   Options
	Cron      string
	Retention Retention
	Targets   []Target
	Notify    notify.Rule
	Scrub     Scrub
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Input 是新建和修改任务的参数。
type Input struct {
	Name      string
	Enabled   bool
	Sources   []string
	Excludes  []string
	Options   Options
	Cron      string
	Retention Retention
	Targets   []string
	// Notify 为 nil 时：新建用默认值，修改保持原值
	Notify *notify.Rule
	// Scrub 为 nil 时：新建是关闭的，修改保持原值（docs/05 §14.4）
	Scrub *Scrub
}

// Service 管理备份任务。
type Service struct {
	db         *db.DB
	repos      *repository.Service
	engine     *engine.Engine
	sched      *scheduler.Scheduler
	events     *events.Broker
	log        *slog.Logger
	sourceRoot string
	now        func() time.Time
	// Notify 校验通知设置里的渠道；为 nil 时不校验（测试）
	Notify *notify.Service
	// InstanceName 返回实例名，备份时用作 --host（docs/03 §4.2）
	InstanceName func(ctx context.Context) string
}

func NewService(d *db.DB, repos *repository.Service, eng *engine.Engine, sched *scheduler.Scheduler, ev *events.Broker, log *slog.Logger, sourceRoot string) *Service {
	return &Service{db: d, repos: repos, engine: eng, sched: sched, events: ev, log: log, sourceRoot: sourceRoot, now: time.Now,
		InstanceName: func(context.Context) string { return "easybackup" }}
}

func uniqueKey(planID string) string { return "plan:" + planID }
func schedKey(planID string) string  { return "plan:" + planID }

func fieldErr(field, msg string) error {
	return apierr.BadRequest(msg).WithDetails(map[string]any{"field": field})
}

// validate 检查并规范化参数。源目录必须是 sourceRoot 下已经存在的目录（docs/03 §4.1）。
func (s *Service) validate(ctx context.Context, in *Input) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 64 {
		return fieldErr("name", "name must be 1-64 characters")
	}
	if len(in.Sources) == 0 {
		return fieldErr("sources", "choose at least one source directory")
	}
	seen := map[string]bool{}
	var sources []string
	for _, src := range in.Sources {
		clean, _, err := sysinfo.ResolveDir(s.sourceRoot, src)
		if err != nil {
			return apierr.BadRequest(fmt.Sprintf("source %q: %s", src, apierr.From(err).Message)).WithDetails(map[string]any{"field": "sources", "source": src})
		}
		if clean == "" {
			return fieldErr("sources", "choose directories under the source root, not the root itself")
		}
		if !seen[clean] {
			seen[clean] = true
			sources = append(sources, clean)
		}
	}
	// 一个源目录在另一个里面时，只保留外层的，restic 不会重复备份，但界面上会让人以为备份了两遍
	in.Sources = nil
	for _, a := range sources {
		nested := false
		for _, b := range sources {
			if a != b && strings.HasPrefix(a, b+"/") {
				nested = true
				break
			}
		}
		if !nested {
			in.Sources = append(in.Sources, a)
		}
	}
	var excludes []string
	for _, e := range in.Excludes {
		e = strings.TrimSpace(e)
		if e == "" || strings.HasPrefix(e, "#") {
			continue
		}
		if len(e) > 1024 {
			return fieldErr("excludes", "an exclude pattern is longer than 1024 characters")
		}
		if _, err := filepath.Match(strings.ReplaceAll(e, "**", "*"), "x"); err != nil {
			return apierr.BadRequest(fmt.Sprintf("exclude %q: %v", e, err)).WithDetails(map[string]any{"field": "excludes"})
		}
		excludes = append(excludes, e)
	}
	in.Excludes = excludes
	in.Cron = strings.TrimSpace(in.Cron)
	if in.Cron != "" {
		if _, err := scheduler.Parse(in.Cron); err != nil {
			return apierr.BadRequest("cron: " + err.Error()).WithDetails(map[string]any{"field": "cron"})
		}
	}
	for _, n := range []int{in.Retention.Last, in.Retention.Hourly, in.Retention.Daily, in.Retention.Weekly, in.Retention.Monthly, in.Retention.Yearly} {
		if n < 0 || n > 10000 {
			return fieldErr("retention", "retention counts must be 0-10000")
		}
	}
	if len(in.Targets) == 0 {
		return fieldErr("targets", "choose at least one repository")
	}
	seenT := map[string]bool{}
	for _, t := range in.Targets {
		if seenT[t] {
			return fieldErr("targets", "a repository is listed twice")
		}
		seenT[t] = true
		if _, err := s.db.Queries().GetRepository(ctx, t); errors.Is(err, sql.ErrNoRows) {
			return apierr.BadRequest("repository not found: " + t).WithDetails(map[string]any{"field": "targets"})
		} else if err != nil {
			return err
		}
	}
	if in.Scrub != nil {
		if err := s.validateScrub(in.Scrub, in.Targets); err != nil {
			return err
		}
	}
	if in.Notify != nil && s.Notify != nil {
		return s.Notify.ValidateRule(ctx, in.Notify)
	}
	return nil
}

func marshal(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func (s *Service) decode(row store.Plan, targets []store.PlanTarget, names map[string]string) (*Plan, error) {
	p := &Plan{
		ID: row.ID, Name: row.Name, Enabled: row.Enabled != 0, Cron: row.Cron,
		CreatedAt: time.UnixMilli(row.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC(),
		Sources: []string{}, Excludes: []string{}, Targets: []Target{},
	}
	for _, f := range []struct {
		raw string
		v   any
	}{{row.SourcesJson, &p.Sources}, {row.ExcludesJson, &p.Excludes}, {row.OptionsJson, &p.Options}, {row.RetentionJson, &p.Retention}} {
		if err := json.Unmarshal([]byte(f.raw), f.v); err != nil {
			return nil, fmt.Errorf("plan %s: %w", row.ID, err)
		}
	}
	p.Notify = notify.ParseRule(row.NotifyJson)
	p.Scrub = parseScrub(row.ScrubJson)
	for _, t := range targets {
		if t.PlanID == row.ID {
			p.Targets = append(p.Targets, Target{RepositoryID: t.RepositoryID, RepositoryName: names[t.RepositoryID]})
		}
	}
	return p, nil
}

func (s *Service) repoNames(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.Queries().ListRepositories(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(rows))
	for _, r := range rows {
		m[r.ID] = r.Name
	}
	return m, nil
}

func (s *Service) List(ctx context.Context) ([]*Plan, error) {
	rows, err := s.db.Queries().ListPlans(ctx)
	if err != nil {
		return nil, err
	}
	targets, err := s.db.Queries().ListPlanTargets(ctx)
	if err != nil {
		return nil, err
	}
	names, err := s.repoNames(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*Plan, 0, len(rows))
	for _, row := range rows {
		p, err := s.decode(row, targets, names)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id string) (*Plan, error) {
	row, err := s.db.Queries().GetPlan(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	targets, err := s.db.Queries().ListTargetsOfPlan(ctx, id)
	if err != nil {
		return nil, err
	}
	names, err := s.repoNames(ctx)
	if err != nil {
		return nil, err
	}
	return s.decode(row, targets, names)
}

func nameErr(err error) error {
	if err != nil && strings.Contains(err.Error(), "plans.name") {
		return ErrNameTaken
	}
	return err
}

func writeTargets(ctx context.Context, q *store.Queries, planID string, targets []string) error {
	if err := q.DeletePlanTargets(ctx, planID); err != nil {
		return err
	}
	for i, t := range targets {
		if err := q.AddPlanTarget(ctx, store.AddPlanTargetParams{PlanID: planID, RepositoryID: t, Position: int64(i)}); err != nil {
			return err
		}
	}
	return nil
}

// Create 新建任务，并按它的计划开始调度。
func (s *Service) Create(ctx context.Context, in Input) (*Plan, error) {
	if err := s.validate(ctx, &in); err != nil {
		return nil, err
	}
	rule := notify.ParseRule("{}")
	if in.Notify != nil {
		rule = *in.Notify
		if rule.Events == nil {
			rule.Events = slices.Clone(notify.DefaultEvents)
		}
		if rule.Channels == nil {
			rule.Channels = []string{}
		}
	}
	scrub := Scrub{Cron: DefaultScrubCron}
	if in.Scrub != nil {
		scrub = *in.Scrub
	}
	id := uuid.NewString()
	now := s.now().UnixMilli()
	err := s.db.Tx(ctx, func(q *store.Queries) error {
		if err := q.CreatePlan(ctx, store.CreatePlanParams{
			ID: id, Name: in.Name, Enabled: boolInt(in.Enabled), SourcesJson: marshal(in.Sources), ExcludesJson: marshal(nonNil(in.Excludes)),
			OptionsJson: marshal(in.Options), Cron: in.Cron, RetentionJson: marshal(in.Retention), NotifyJson: marshal(rule),
			ScrubJson: marshal(scrub), CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		return writeTargets(ctx, q, id, in.Targets)
	})
	if err != nil {
		return nil, nameErr(err)
	}
	p, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.schedule(p)
	s.log.Info("plan created", "name", p.Name, "targets", len(p.Targets), "cron", p.Cron)
	return p, nil
}

// Update 修改任务。已经在运行的不受影响，下一次运行用新的设置。
func (s *Service) Update(ctx context.Context, id string, in Input) (*Plan, error) {
	cur, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.validate(ctx, &in); err != nil {
		return nil, err
	}
	rule := cur.Notify
	if in.Notify != nil {
		rule = *in.Notify
		if rule.Events == nil {
			rule.Events = slices.Clone(notify.DefaultEvents)
		}
		if rule.Channels == nil {
			rule.Channels = []string{}
		}
	}
	scrub := cur.Scrub
	if in.Scrub != nil {
		scrub = *in.Scrub
	}
	// 检查用的仓库被移出了目标：改用第一个目标（scrubTarget 也这样取，这里把设置一起改掉）
	if scrub.RepositoryID != "" && !slices.Contains(in.Targets, scrub.RepositoryID) {
		scrub.RepositoryID = ""
	}
	err = s.db.Tx(ctx, func(q *store.Queries) error {
		if err := q.UpdatePlan(ctx, store.UpdatePlanParams{
			Name: in.Name, Enabled: boolInt(in.Enabled), SourcesJson: marshal(in.Sources), ExcludesJson: marshal(nonNil(in.Excludes)),
			OptionsJson: marshal(in.Options), Cron: in.Cron, RetentionJson: marshal(in.Retention), NotifyJson: marshal(rule),
			ScrubJson: marshal(scrub), UpdatedAt: s.now().UnixMilli(), ID: id,
		}); err != nil {
			return err
		}
		return writeTargets(ctx, q, id, in.Targets)
	})
	if err != nil {
		return nil, nameErr(err)
	}
	p, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.schedule(p)
	return p, nil
}

// SetEnabled 启用或停用任务。停用后计划不再触发，仍然可以手动运行。
func (s *Service) SetEnabled(ctx context.Context, id string, enabled bool) (*Plan, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	if err := s.db.Queries().SetPlanEnabled(ctx, store.SetPlanEnabledParams{Enabled: boolInt(enabled), UpdatedAt: s.now().UnixMilli(), ID: id}); err != nil {
		return nil, err
	}
	p, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.schedule(p)
	return p, nil
}

// Delete 删除任务。仓库里的快照不删除；正在排队或运行时不能删除。
func (s *Service) Delete(ctx context.Context, id string) error {
	p, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if s.engine.Active(uniqueKey(id)) || s.engine.Active(scrubKey(id)) {
		return ErrRunning
	}
	if _, err := s.db.Queries().DeletePlan(ctx, id); err != nil {
		return err
	}
	s.sched.Remove(schedKey(id))
	s.sched.Remove(scrubKey(id))
	s.log.Info("plan deleted (snapshots kept)", "name", p.Name)
	return nil
}

// NextRun 返回任务下一次按计划运行的时刻；停用或没有计划时返回零值。
func (s *Service) NextRun(id string) time.Time { return s.sched.NextRun(schedKey(id)) }

// LastRun 是任务最近一次运行的整体结果。
type LastRun struct {
	GroupID    string
	Status     string
	QueuedAt   time.Time
	FinishedAt *time.Time
}

// Last 返回任务最近一次运行的整体结果，还没有运行过时返回 nil。
func (s *Service) Last(ctx context.Context, id string) (*LastRun, error) {
	g, err := s.db.Queries().LastPlanGroup(ctx, sql.NullString{String: id, Valid: true})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !g.Valid) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	runs, err := s.engine.Group(ctx, g.String)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	lr := &LastRun{GroupID: g.String, Status: engine.GroupStatus(runs), QueuedAt: runs[0].QueuedAt}
	for _, r := range runs {
		if r.FinishedAt == nil {
			lr.FinishedAt = nil
			break
		}
		if lr.FinishedAt == nil || r.FinishedAt.After(*lr.FinishedAt) {
			lr.FinishedAt = r.FinishedAt
		}
	}
	return lr, nil
}

// LoadSchedules 启动时按数据库里的任务设置计划。
func (s *Service) LoadSchedules(ctx context.Context) error {
	list, err := s.List(ctx)
	if err != nil {
		return err
	}
	for _, p := range list {
		s.schedule(p)
	}
	return nil
}

func (s *Service) schedule(p *Plan) {
	s.scheduleScrub(p)
	if !p.Enabled || p.Cron == "" {
		s.sched.Remove(schedKey(p.ID))
		return
	}
	id := p.ID
	if err := s.sched.Set(schedKey(id), p.Cron, func() { s.scheduled(id) }); err != nil {
		s.log.Error("schedule plan", "plan", p.Name, "cron", p.Cron, "err", err)
	}
}

// scheduled 是计划到点时的回调：放进队列。上一次还没结束时跳过，记一条日志（docs/03 §5.2）。
func (s *Service) scheduled(id string) {
	ctx := context.Background()
	_, _, err := s.Run(ctx, id, engine.TriggerSchedule)
	switch {
	case errors.Is(err, ErrRunning):
		s.log.Warn("scheduled backup skipped: the previous run has not finished", "plan", id)
	case err != nil:
		s.log.Error("scheduled backup", "plan", id, "err", err)
	}
}

// Run 把任务的一次运行放进队列：每个目标一条运行记录，用同一个分组 ID 关联，按目标的顺序执行（docs/03 §4.2）。
func (s *Service) Run(ctx context.Context, id, trigger string) (string, []string, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return "", nil, err
	}
	group := uuid.NewString()
	jobs := make([]engine.Job, 0, len(p.Targets))
	for _, t := range p.Targets {
		locks, err := s.repos.LocksOf(ctx, t.RepositoryID)
		if err != nil {
			return "", nil, err
		}
		repoID := t.RepositoryID
		jobs = append(jobs, engine.Job{
			Kind: engine.KindBackup, Trigger: trigger, PlanID: p.ID, RepositoryID: repoID, GroupID: group,
			Locks: locks, Unique: uniqueKey(p.ID),
			Op: func(ctx context.Context, run *engine.Run) engine.Result { return s.backup(ctx, run, p.ID, repoID) },
		})
	}
	ids, err := s.engine.EnqueueAll(ctx, jobs)
	if errors.Is(err, engine.ErrDuplicate) {
		return "", nil, ErrRunning
	}
	if err != nil {
		return "", nil, err
	}
	return group, ids, nil
}

// Summary 是一次备份的汇总，保存在运行记录的 summary 里。
type Summary struct {
	Backup *restic.BackupSummary `json:"backup,omitempty"`
	// FileErrors 是读不了的文件数，Errors 是前几条（docs/03 §4.2：退出码 3 是有警告）
	FileErrors int      `json:"fileErrors,omitempty"`
	Errors     []string `json:"errors,omitempty"`
	// Removed 是保留策略删除的快照数；ForgetError 是 forget 失败的原因
	Removed     int    `json:"removed,omitempty"`
	ForgetError string `json:"forgetError,omitempty"`
}

// maxFileErrors 是汇总里保留的读不了的文件条数，其余的在运行日志里。
const maxFileErrors = 20

// backup 对一个目标执行一次备份（docs/03 §4.2）：restic backup，成功或有警告时应用保留策略，然后刷新快照缓存和统计。
func (s *Service) backup(ctx context.Context, run *engine.Run, planID, repoID string) engine.Result {
	p, err := s.Get(ctx, planID)
	if err != nil {
		return engine.Result{Err: err}
	}
	paths := make([]string, len(p.Sources))
	for i, src := range p.Sources {
		// 快照里记录的是容器里的绝对路径（docs/03 §6），路径固定用 / 分隔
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
	run.Logf("repository %s (%s), sources %s", c.Repo.Name, c.Session.URL, strings.Join(paths, ", "))

	sum := &Summary{}
	var backup *restic.BackupSummary
	// 加锁失败（上次被强制结束后留下的锁）时先清除过期的锁再试一次（docs/03 §1.3）
	err = c.Session.Repo.RetryLocked(ctx, run.Logf, func() error {
		var err error
		backup, err = c.Session.Repo.Backup(ctx, restic.BackupRequest{
			Host: s.InstanceName(ctx), Tags: []string{restic.PlanTag(p.ID)}, Paths: paths, Excludes: p.Excludes,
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
				}
			},
		})
		return err
	})
	sum.Backup = backup
	status := engine.StatusSuccess
	switch {
	case err == nil:
	case restic.ExitCode(err) == restic.ExitPartial && backup != nil:
		status = engine.StatusWarning
	default:
		if ctx.Err() == nil && restic.ExitCode(err) == restic.ExitLockFailed {
			err = fmt.Errorf("%w (the repository is locked by another process; if no other process is using it, unlock it in the repository page)", err)
		}
		return engine.Result{Summary: sum, Err: err}
	}
	if backup == nil || backup.SnapshotID == "" {
		return engine.Result{Summary: sum, Err: errors.New("backup finished without a snapshot id")}
	}
	run.Logf("snapshot %s: %d new, %d changed, %d unmodified files, %d bytes added",
		backup.SnapshotID, backup.FilesNew, backup.FilesChanged, backup.FilesUnmodified, backup.DataAdded)

	// 保留策略：forget 失败不改变快照已经生成这个事实，记为有警告（docs/03 §4.2）
	if keep := p.Retention.restic(); !keep.Empty() && ctx.Err() == nil {
		var removed []restic.Snapshot
		ferr := c.Session.Repo.RetryLocked(ctx, run.Logf, func() error {
			var err error
			removed, err = c.Session.Repo.ForgetPlan(ctx, p.ID, keep)
			return err
		})
		if ferr != nil {
			status = engine.StatusWarning
			sum.ForgetError = s.repos.Redact(ferr.Error())
			run.Logf("forget failed: %v", ferr)
		} else {
			sum.Removed = len(removed)
			run.Logf("retention policy removed %d snapshot(s)", len(removed))
		}
	}
	// 刷新快照缓存和统计。用不随取消结束的 ctx：快照已经生成，缓存要跟上
	bg := context.WithoutCancel(ctx)
	if err := s.repos.RefreshSnapshots(bg, c); err != nil {
		run.Logf("refresh snapshots: %v", err)
	}
	s.repos.SaveStats(bg, c.Repo, c.Session)
	return engine.Result{Status: status, SnapshotID: backup.SnapshotID, Summary: sum}
}

func nonNil(a []string) []string {
	if a == nil {
		return []string{}
	}
	return a
}

// Cancel 取消任务正在排队或运行的这次运行。
func (s *Service) Cancel(ctx context.Context, id string) error {
	last, err := s.Last(ctx, id)
	if err != nil {
		return err
	}
	if last == nil {
		if _, err := s.Get(ctx, id); err != nil {
			return err
		}
		return apierr.Conflict("this plan is not queued or running")
	}
	return s.engine.CancelGroup(ctx, last.GroupID)
}
