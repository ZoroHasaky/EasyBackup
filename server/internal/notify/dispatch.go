package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"easybackup/internal/apierr"
	"easybackup/internal/engine"
)

// 任务可以选择的事件（docs/03 §10.2）。部分成功算“有警告”
const (
	RuleSuccess = "success"
	RuleWarning = "warning"
	RuleFailed  = "failed"
	// RuleScrub 是源文件检查有发现（疑似损坏、读不了的文件）或检查失败（docs/05 §14.6）
	RuleScrub = "scrub"
)

// DefaultEvents 是任务默认通知的事件：只通知警告和失败，源文件检查的发现也算。
// 已有任务存的是当时的事件列表，不带 scrub；开启检查要编辑任务，那时在界面上勾选。
var DefaultEvents = []string{RuleWarning, RuleFailed, RuleScrub}

// SettingMaintenanceChannels 是 settings 表里校验、清理失败时通知的渠道（JSON 数组）。
const SettingMaintenanceChannels = "notify.maintenanceChannels"

// Rule 是一个任务的通知设置，保存在 plans.notify_json。
type Rule struct {
	Channels []string `json:"channels"`
	Events   []string `json:"events"`
}

// ParseRule 读取 notify_json。还没有设置过（空对象）时事件取默认值。
func ParseRule(raw string) Rule {
	var r Rule
	_ = json.Unmarshal([]byte(raw), &r)
	if r.Channels == nil {
		r.Channels = []string{}
	}
	if r.Events == nil {
		r.Events = slices.Clone(DefaultEvents)
	}
	return r
}

// ValidateRule 检查事件的取值和渠道是否存在，去掉重复。没有给事件（nil）时用默认值。
func (s *Service) ValidateRule(ctx context.Context, r *Rule) error {
	if r.Events == nil {
		r.Events = slices.Clone(DefaultEvents)
	}
	events := []string{}
	for _, e := range r.Events {
		if e != RuleSuccess && e != RuleWarning && e != RuleFailed && e != RuleScrub {
			return apierr.BadRequest("unknown notification event " + e).WithDetails(map[string]any{"field": "notify"})
		}
		if !slices.Contains(events, e) {
			events = append(events, e)
		}
	}
	r.Events = events
	channels := []string{}
	for _, id := range r.Channels {
		if slices.Contains(channels, id) {
			continue
		}
		if _, err := s.db.Queries().GetNotifyChannel(ctx, id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.BadRequest("notification channel not found: " + id).WithDetails(map[string]any{"field": "notify"})
			}
			return err
		}
		channels = append(channels, id)
	}
	r.Channels = channels
	return nil
}

// Dispatcher 把运行的结果变成通知：一次任务运行的各目标都结束后发一条（docs/03 §10.2），
// 校验和清理失败时发给系统设置里的渠道。挂在 engine.OnFinish 上。
type Dispatcher struct {
	// ctx 是服务的生命周期：停止时不再等待重试
	ctx    context.Context
	svc    *Service
	engine *engine.Engine
	// Loc 是通知里时间的时区（容器的 TZ）
	Loc *time.Location

	mu sync.Mutex
	// sent 记下已经通知过的分组：同一组的两条记录几乎同时结束时，两次回调都可能看到整组已结束
	sent map[string]time.Time
}

func NewDispatcher(ctx context.Context, svc *Service, eng *engine.Engine, loc *time.Location) *Dispatcher {
	return &Dispatcher{ctx: ctx, svc: svc, engine: eng, Loc: loc, sent: map[string]time.Time{}}
}

// OnFinish 是 engine.OnFinish 的回调。读数据库、发送都放到后台，不拖慢引擎。
func (d *Dispatcher) OnFinish(r *engine.Record) {
	switch {
	case r.Kind == engine.KindBackup && r.GroupID != "" && r.PlanID != "":
	case (r.Kind == engine.KindCheck || r.Kind == engine.KindPrune) && r.Status == engine.StatusFailed:
	case r.Kind == engine.KindScrub && r.PlanID != "" && (r.Status == engine.StatusWarning || r.Status == engine.StatusFailed):
	default:
		return
	}
	d.svc.wg.Add(1)
	go func() {
		defer d.svc.wg.Done()
		ctx := d.ctx
		var err error
		switch r.Kind {
		case engine.KindBackup:
			err = d.backupDone(ctx, r)
		case engine.KindScrub:
			err = d.scrubDone(ctx, r)
		default:
			err = d.maintenanceFailed(ctx, r)
		}
		if err != nil {
			d.svc.log.Warn("compose notification", "run", r.ID, "err", err)
		}
	}()
}

// once 返回这个分组是不是第一次通知。顺带清掉一天前的记录。
func (d *Dispatcher) once(group string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if _, ok := d.sent[group]; ok {
		return false
	}
	for g, t := range d.sent {
		if now.Sub(t) > 24*time.Hour {
			delete(d.sent, g)
		}
	}
	d.sent[group] = now
	return true
}

func (d *Dispatcher) backupDone(ctx context.Context, r *engine.Record) error {
	runs, err := d.engine.Group(ctx, r.GroupID)
	if err != nil {
		return err
	}
	status := engine.GroupStatus(runs)
	var event string
	switch status {
	case engine.StatusSuccess:
		event = RuleSuccess
	case engine.StatusWarning, engine.GroupPartial:
		event = RuleWarning
	case engine.StatusFailed:
		event = RuleFailed
	default:
		// 还有排队或运行中的目标；或者用户取消、服务停止造成的中断：不通知
		return nil
	}
	q := d.svc.db.Queries()
	p, err := q.GetPlan(ctx, r.PlanID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rule := ParseRule(p.NotifyJson)
	if len(rule.Channels) == 0 || !slices.Contains(rule.Events, event) || !d.once(r.GroupID) {
		return nil
	}
	inst := d.svc.InstanceName(ctx)
	m := Message{Event: "backup." + event, Instance: inst, Plan: p.Name}
	switch event {
	case RuleSuccess:
		m.Level, m.Title = LevelInfo, fmt.Sprintf("[%s] 备份成功：%s", inst, p.Name)
	case RuleWarning:
		m.Level, m.Title = LevelWarning, fmt.Sprintf("[%s] 备份有警告：%s", inst, p.Name)
		if status == engine.GroupPartial {
			m.Title = fmt.Sprintf("[%s] 备份部分成功：%s", inst, p.Name)
		}
	default:
		m.Level, m.Title = LevelError, fmt.Sprintf("[%s] 备份失败：%s", inst, p.Name)
	}
	m.Text = d.backupText(ctx, p.Name, runs)
	d.svc.Send(ctx, rule.Channels, m)
	return nil
}

// backupSummary 是 plan.Summary 里通知用到的字段（plan 包引用了 notify，这里不能反过来引用它）。
type backupSummary struct {
	Backup *struct {
		FilesNew     int64 `json:"files_new"`
		FilesChanged int64 `json:"files_changed"`
		DataAdded    int64 `json:"data_added"`
	} `json:"backup"`
	FileErrors  int    `json:"fileErrors"`
	ForgetError string `json:"forgetError"`
}

var statusText = map[string]string{
	engine.StatusSuccess: "成功", engine.StatusWarning: "有警告", engine.StatusFailed: "失败",
	engine.StatusCancelled: "已取消", engine.StatusInterrupted: "已中断",
}

// backupText 是备份通知的正文：开始时间和耗时，然后每个目标一段。
func (d *Dispatcher) backupText(ctx context.Context, planName string, runs []*engine.Record) string {
	var b strings.Builder
	var start, end time.Time
	for _, r := range runs {
		if r.StartedAt != nil && (start.IsZero() || r.StartedAt.Before(start)) {
			start = *r.StartedAt
		}
		if r.FinishedAt != nil && r.FinishedAt.After(end) {
			end = *r.FinishedAt
		}
	}
	fmt.Fprintf(&b, "任务：%s\n", planName)
	if !start.IsZero() {
		fmt.Fprintf(&b, "开始：%s，耗时 %s\n", start.In(d.Loc).Format("2006-01-02 15:04:05"), duration(end.Sub(start)))
	}
	for _, r := range runs {
		name := r.RepositoryID
		if repo, err := d.svc.db.Queries().GetRepository(ctx, r.RepositoryID); err == nil {
			name = repo.Name
		}
		fmt.Fprintf(&b, "\n目标 %s：%s\n", name, statusText[r.Status])
		var sum backupSummary
		_ = json.Unmarshal(r.Summary, &sum)
		if sum.Backup != nil {
			fmt.Fprintf(&b, "  新增 %d 个文件，修改 %d 个，新增数据 %s\n", sum.Backup.FilesNew, sum.Backup.FilesChanged, size(sum.Backup.DataAdded))
		}
		if r.SnapshotID != "" {
			short := r.SnapshotID
			if len(short) > 8 {
				short = short[:8]
			}
			fmt.Fprintf(&b, "  快照 %s\n", short)
		}
		if sum.FileErrors > 0 {
			fmt.Fprintf(&b, "  %d 个文件读取失败，详见运行日志\n", sum.FileErrors)
		}
		if sum.ForgetError != "" {
			fmt.Fprintf(&b, "  保留策略没有执行：%s\n", firstLines(sum.ForgetError, 2))
		}
		if r.Error != "" && r.Status != engine.StatusSuccess && r.Status != engine.StatusWarning {
			fmt.Fprintf(&b, "  错误：%s\n", firstLines(r.Error, 3))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// scrubSummary 是 plan.ScrubSummary 里通知用到的字段。
type scrubSummary struct {
	Suspects []struct {
		Path string `json:"path"`
	} `json:"suspects"`
	SuspectCount int      `json:"suspectCount"`
	FileErrors   int      `json:"fileErrors"`
	Errors       []string `json:"errors"`
}

// scrubDone 在源文件检查有发现或失败时通知任务选的渠道（docs/05 §14.6）。
func (d *Dispatcher) scrubDone(ctx context.Context, r *engine.Record) error {
	p, err := d.svc.db.Queries().GetPlan(ctx, r.PlanID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rule := ParseRule(p.NotifyJson)
	if len(rule.Channels) == 0 || !slices.Contains(rule.Events, RuleScrub) || !d.once(r.ID) {
		return nil
	}
	name := r.RepositoryID
	if repo, err := d.svc.db.Queries().GetRepository(ctx, r.RepositoryID); err == nil {
		name = repo.Name
	}
	inst := d.svc.InstanceName(ctx)
	m := Message{Event: EventScrubWarning, Level: LevelWarning, Instance: inst, Plan: p.Name,
		Title: fmt.Sprintf("[%s] 源文件疑似损坏：%s", inst, p.Name)}
	var sum scrubSummary
	_ = json.Unmarshal(r.Summary, &sum)
	if r.Status == engine.StatusFailed {
		m.Event, m.Level, m.Title = EventScrubFailed, LevelError, fmt.Sprintf("[%s] 源文件检查失败：%s", inst, p.Name)
	} else if sum.SuspectCount == 0 {
		m.Title = fmt.Sprintf("[%s] 源文件读取失败：%s", inst, p.Name)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "任务：%s\n仓库：%s\n", p.Name, name)
	if r.StartedAt != nil && r.FinishedAt != nil {
		fmt.Fprintf(&b, "开始：%s，耗时 %s\n", r.StartedAt.In(d.Loc).Format("2006-01-02 15:04:05"), duration(r.FinishedAt.Sub(*r.StartedAt)))
	}
	if sum.SuspectCount > 0 {
		fmt.Fprintf(&b, "\n%d 个文件内容变了，但大小和修改时间没变，可能已经损坏：\n", sum.SuspectCount)
		for i, f := range sum.Suspects {
			if i == 10 {
				b.WriteString("  …\n")
				break
			}
			fmt.Fprintf(&b, "  %s\n", truncateRunes(f.Path, 300))
		}
		b.WriteString("损坏前的内容还在快照里，可以在任务详情里恢复。\n")
	}
	if sum.FileErrors > 0 {
		fmt.Fprintf(&b, "\n%d 个文件读取失败：\n", sum.FileErrors)
		for i, e := range sum.Errors {
			if i == 10 {
				b.WriteString("  …\n")
				break
			}
			fmt.Fprintf(&b, "  %s\n", truncateRunes(e, 300))
		}
	}
	if r.Status == engine.StatusFailed && r.Error != "" {
		fmt.Fprintf(&b, "错误：%s\n", firstLines(r.Error, 3))
	}
	m.Text = strings.TrimRight(b.String(), "\n")
	d.svc.Send(ctx, rule.Channels, m)
	return nil
}

func (d *Dispatcher) maintenanceFailed(ctx context.Context, r *engine.Record) error {
	var channels []string
	if err := d.svc.db.GetSetting(ctx, SettingMaintenanceChannels, &channels); err != nil || len(channels) == 0 {
		return nil
	}
	if !d.once(r.ID) {
		return nil
	}
	name := r.RepositoryID
	if repo, err := d.svc.db.Queries().GetRepository(ctx, r.RepositoryID); err == nil {
		name = repo.Name
	}
	inst := d.svc.InstanceName(ctx)
	m := Message{Event: EventCheckFailed, Level: LevelError, Instance: inst, Plan: name, Title: fmt.Sprintf("[%s] 仓库校验失败：%s", inst, name)}
	if r.Kind == engine.KindPrune {
		m.Event, m.Title = EventPruneFailed, fmt.Sprintf("[%s] 仓库清理失败：%s", inst, name)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "仓库：%s\n", name)
	if r.StartedAt != nil && r.FinishedAt != nil {
		fmt.Fprintf(&b, "开始：%s，耗时 %s\n", r.StartedAt.In(d.Loc).Format("2006-01-02 15:04:05"), duration(r.FinishedAt.Sub(*r.StartedAt)))
	}
	if r.Error != "" {
		fmt.Fprintf(&b, "错误：%s\n", firstLines(r.Error, 3))
	}
	m.Text = strings.TrimRight(b.String(), "\n")
	d.svc.Send(ctx, channels, m)
	return nil
}

// firstLines 取前 n 行，每行最多 300 个字符。
func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "…")
	}
	for i, l := range lines {
		lines[i] = truncateRunes(l, 300)
	}
	return strings.Join(lines, "\n  ")
}

func duration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分 %d 秒", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d 小时 %d 分", int(d.Hours()), int(d.Minutes())%60)
}

// size 用 1024 进位显示字节数，与界面一致。
func size(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	v, i := float64(n)/unit, 0
	for v >= unit && i < 4 {
		v /= unit
		i++
	}
	return fmt.Sprintf("%.1f %cB", v, "KMGTP"[i])
}
