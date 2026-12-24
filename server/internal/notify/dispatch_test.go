package notify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"easybackup/internal/db/store"
	"easybackup/internal/engine"
	"easybackup/internal/events"
	"easybackup/internal/logging"
)

// TestDispatcher：一次任务运行的各目标都结束后只发一条；按任务选择的事件过滤；校验、清理失败发给系统设置里的渠道。
func TestDispatcher(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	retryDelays = []time.Duration{time.Millisecond}
	var mu sync.Mutex
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
	}))
	defer srv.Close()
	ch, err := s.Create(ctx, &Channel{Name: "hook", Type: TypeWebhook, Enabled: true, Secret: Secret{URL: srv.URL},
		Config: Config{BodyTemplate: `{"title": {{json .Title}}, "text": {{json .Text}}, "event": {{json .Event}}}`}})
	if err != nil {
		t.Fatal(err)
	}

	q := s.db.Queries()
	now := time.Now().UnixMilli()
	if err := q.CreateStorage(ctx, store.CreateStorageParams{ID: "s1", Name: "s", Type: "s3", ConfigJson: "{}", SecretEnc: []byte{}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"oss", "dav"} {
		if err := q.CreateRepository(ctx, store.CreateRepositoryParams{ID: r, Name: r + "-repo", StorageID: "s1", Path: r, PasswordEnc: []byte{},
			OptionsJson: "{}", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	rule := func(events ...string) string {
		b, _ := json.Marshal(Rule{Channels: []string{ch.ID, "deleted-channel"}, Events: events})
		return string(b)
	}
	for id, nj := range map[string]string{"p-default": "{}", "p-success": rule(RuleSuccess), "p-none": `{"channels":[],"events":["failed"]}`} {
		if err := q.CreatePlan(ctx, store.CreatePlanParams{ID: id, Name: id, Enabled: 1, SourcesJson: `["a"]`, ExcludesJson: "[]", OptionsJson: "{}",
			RetentionJson: "{}", NotifyJson: nj, ScrubJson: "{}", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	// 默认规则：事件是警告和失败，但没有渠道
	if r := ParseRule("{}"); len(r.Channels) != 0 || strings.Join(r.Events, ",") != "warning,failed,scrub" {
		t.Fatalf("%+v", r)
	}
	if err := q.UpdatePlan(ctx, store.UpdatePlanParams{ID: "p-default", Name: "p-default", Enabled: 1, SourcesJson: `["a"]`, ExcludesJson: "[]",
		OptionsJson: "{}", RetentionJson: "{}", NotifyJson: `{"channels":["` + ch.ID + `"]}`, ScrubJson: "{}", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	eng := engine.New(s.db, events.New(), &logging.Secrets{}, quiet, engine.Options{Workers: 2, LogDir: filepath.Join(t.TempDir(), "logs")})
	d := NewDispatcher(ctx, s, eng, time.UTC)
	eng.OnFinish = d.OnFinish
	engCtx, stop := context.WithCancel(ctx)
	if err := eng.Start(engCtx); err != nil {
		t.Fatal(err)
	}
	defer func() { stop(); eng.Wait() }()

	type result struct {
		status string
		err    error
	}
	runPlan := func(planID string, results ...result) {
		t.Helper()
		group := planID + "-" + time.Now().Format("150405.000000")
		var jobs []engine.Job
		for i, r := range results {
			repo := []string{"oss", "dav"}[i]
			jobs = append(jobs, engine.Job{Kind: engine.KindBackup, Trigger: engine.TriggerManual, PlanID: planID, RepositoryID: repo, GroupID: group,
				Unique: "plan:" + planID, Op: func(context.Context, *engine.Run) engine.Result {
					return engine.Result{Status: r.status, Err: r.err, SnapshotID: "abcdef0123456789",
						Summary: map[string]any{"backup": map[string]any{"files_new": 3, "files_changed": 1, "data_added": 2048}}}
				}})
		}
		if _, err := eng.EnqueueAll(ctx, jobs); err != nil {
			t.Fatal(err)
		}
		for range 200 {
			runs, _ := eng.Group(ctx, group)
			if st := engine.GroupStatus(runs); st != engine.StatusQueued && st != engine.StatusRunning {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		s.Wait()
	}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(got)
	}

	// 默认规则：成功不通知
	runPlan("p-default", result{status: engine.StatusSuccess}, result{status: engine.StatusSuccess})
	if n := count(); n != 0 {
		t.Fatalf("success notified under the default rule: %v", got)
	}
	// 一个成功一个失败：部分成功，只发一条，列出两个目标
	runPlan("p-default", result{status: engine.StatusSuccess}, result{err: errors.New("Fatal: wrong password or no key found\nsecond line")})
	if n := count(); n != 1 {
		t.Fatalf("want 1 notification, got %v", got)
	}
	m := got[0]
	text := m["text"].(string)
	if m["event"] != "backup.warning" || !strings.Contains(m["title"].(string), "部分成功：p-default") ||
		!strings.Contains(text, "目标 oss-repo：成功") || !strings.Contains(text, "目标 dav-repo：失败") ||
		!strings.Contains(text, "新增 3 个文件，修改 1 个，新增数据 2.0 KB") || !strings.Contains(text, "快照 abcdef01") ||
		!strings.Contains(text, "错误：Fatal: wrong password") {
		t.Fatalf("%v", m)
	}
	// 勾选“成功”的任务：成功时通知；失败没有勾选，不通知
	runPlan("p-success", result{status: engine.StatusSuccess})
	runPlan("p-success", result{err: errors.New("boom")})
	if n := count(); n != 2 || got[1]["event"] != "backup.success" {
		t.Fatalf("%v", got)
	}
	// 没有渠道
	runPlan("p-none", result{err: errors.New("boom")})
	if count() != 2 {
		t.Fatalf("%v", got)
	}

	// 校验失败：没有设置维护通知的渠道时不发；设置后发
	check := func() {
		id, err := eng.Enqueue(ctx, engine.Job{Kind: engine.KindCheck, Trigger: engine.TriggerSchedule, RepositoryID: "oss",
			Op: func(context.Context, *engine.Run) engine.Result {
				return engine.Result{Err: errors.New("Fatal: repository contains errors")}
			}})
		if err != nil {
			t.Fatal(err)
		}
		for range 200 {
			if r, _ := eng.Get(ctx, id); r.Status == engine.StatusFailed {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		s.Wait()
	}
	check()
	if count() != 2 {
		t.Fatalf("%v", got)
	}
	if err := s.db.PutSetting(ctx, SettingMaintenanceChannels, []string{ch.ID}); err != nil {
		t.Fatal(err)
	}
	check()
	if count() != 3 || got[2]["event"] != EventCheckFailed || !strings.Contains(got[2]["title"].(string), "仓库校验失败：oss-repo") ||
		!strings.Contains(got[2]["text"].(string), "repository contains errors") {
		t.Fatalf("%v", got)
	}

	// 源文件检查（docs/05 §14.6）：有发现或失败时发给任务的渠道，没有发现时不发；没有勾选 scrub 的任务不发
	scrub := func(planID, status string, err error) {
		t.Helper()
		id, qerr := eng.Enqueue(ctx, engine.Job{Kind: engine.KindScrub, Trigger: engine.TriggerSchedule, PlanID: planID, RepositoryID: "dav",
			Op: func(context.Context, *engine.Run) engine.Result {
				return engine.Result{Status: status, Err: err, Summary: map[string]any{
					"suspects": []map[string]any{{"path": "/sources/photos/a.jpg"}}, "suspectCount": 1, "fileErrors": 1,
					"errors": []string{"/sources/photos/b.jpg: input/output error"}}}
			}})
		if qerr != nil {
			t.Fatal(qerr)
		}
		for range 200 {
			if r, _ := eng.Get(ctx, id); r.Status != engine.StatusQueued && r.Status != engine.StatusRunning {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		s.Wait()
	}
	scrub("p-default", engine.StatusSuccess, nil)
	scrub("p-success", engine.StatusWarning, nil)
	if count() != 3 {
		t.Fatalf("%v", got)
	}
	scrub("p-default", engine.StatusWarning, nil)
	if count() != 4 || got[3]["event"] != EventScrubWarning || !strings.Contains(got[3]["title"].(string), "源文件疑似损坏：p-default") ||
		!strings.Contains(got[3]["text"].(string), "/sources/photos/a.jpg") || !strings.Contains(got[3]["text"].(string), "input/output error") ||
		!strings.Contains(got[3]["text"].(string), "仓库：dav-repo") {
		t.Fatalf("%v", got[3])
	}
	scrub("p-default", "", errors.New("this plan has no snapshot in the repository yet"))
	if count() != 5 || got[4]["event"] != EventScrubFailed || !strings.Contains(got[4]["text"].(string), "no snapshot") {
		t.Fatalf("%v", got[4])
	}

	// ValidateRule：未知事件、不存在的渠道
	if err := s.ValidateRule(ctx, &Rule{Events: []string{"partial"}}); field(err) != "notify" {
		t.Fatalf("%v", err)
	}
	if err := s.ValidateRule(ctx, &Rule{Channels: []string{"nope"}}); field(err) != "notify" {
		t.Fatalf("%v", err)
	}
	r := Rule{Channels: []string{ch.ID, ch.ID}, Events: []string{RuleFailed, RuleFailed}}
	if err := s.ValidateRule(ctx, &r); err != nil || len(r.Channels) != 1 || len(r.Events) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}
