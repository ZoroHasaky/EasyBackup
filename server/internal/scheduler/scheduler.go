// Package scheduler 按 cron 表达式触发操作：任务的备份计划，以及仓库的清理和校验计划（docs/03 §5.1）。
//
// 用 robfig/cron/v3 解析 5 段表达式，时区取容器的 TZ（Go 启动时按 TZ 设置 time.Local）。
// 容器停机期间错过的计划不补跑，下一个时间点照常运行。
package scheduler

import (
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Parse 解析 5 段 cron 表达式（也接受 @daily、@hourly 这类写法）。不接受 CRON_TZ=：时区统一取容器的 TZ。
func Parse(spec string) (cron.Schedule, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, errors.New("empty cron expression")
	}
	if strings.Contains(spec, "TZ=") {
		return nil, errors.New("time zone prefixes are not supported; the container's TZ is used")
	}
	return parser.Parse(spec)
}

// Next 返回表达式在 from 之后的 n 个运行时刻。
func Next(spec string, from time.Time, n int) ([]time.Time, error) {
	s, err := Parse(spec)
	if err != nil {
		return nil, err
	}
	out := make([]time.Time, 0, n)
	t := from
	for range n {
		t = s.Next(t)
		if t.IsZero() {
			break
		}
		out = append(out, t)
	}
	return out, nil
}

// Scheduler 管理一组按 key 区分的定时操作，例如 "plan:<id>"、"prune:<id>"。
type Scheduler struct {
	c       *cron.Cron
	log     *slog.Logger
	mu      sync.Mutex
	entries map[string]cron.EntryID
}

func New(loc *time.Location, log *slog.Logger) *Scheduler {
	if loc == nil {
		loc = time.Local
	}
	return &Scheduler{c: cron.New(cron.WithLocation(loc), cron.WithParser(parser)), log: log, entries: map[string]cron.EntryID{}}
}

// Start 开始计时，Stop 停止并等正在执行的回调返回。回调只负责把操作放进队列，很快返回。
func (s *Scheduler) Start() { s.c.Start() }
func (s *Scheduler) Stop()  { <-s.c.Stop().Done() }

// Set 设置 key 的计划，替换原来的。spec 为空时等于 Remove。
func (s *Scheduler) Set(key, spec string, fn func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(key)
	if strings.TrimSpace(spec) == "" {
		return nil
	}
	sched, err := Parse(spec)
	if err != nil {
		return err
	}
	s.entries[key] = s.c.Schedule(sched, cron.FuncJob(fn))
	return nil
}

// Remove 删除 key 的计划。
func (s *Scheduler) Remove(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(key)
}

func (s *Scheduler) removeLocked(key string) {
	if id, ok := s.entries[key]; ok {
		s.c.Remove(id)
		delete(s.entries, key)
	}
}

// NextRun 返回 key 下一次运行的时刻，没有计划时返回零值。
func (s *Scheduler) NextRun(key string) time.Time {
	s.mu.Lock()
	id, ok := s.entries[key]
	s.mu.Unlock()
	if !ok {
		return time.Time{}
	}
	e := s.c.Entry(id)
	if e.Next.IsZero() && e.Schedule != nil {
		// 还没有 Start 时 cron 不计算 Next
		return e.Schedule.Next(time.Now())
	}
	return e.Next
}
