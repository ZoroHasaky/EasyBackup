package restic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// 标签（docs/03 §4.3）
const (
	TagKeep     = "eb-keep"
	TagSelftest = "eb-selftest"
	tagPlan     = "eb-plan-"
	tagScrub    = "eb-scrub-"
)

// PlanTag 返回任务的快照标签 eb-plan-<任务 ID>。
func PlanTag(planID string) string { return tagPlan + planID }

// ScrubTag 返回源文件检查的临时快照的标签 eb-scrub-<任务 ID>（docs/05 §14.3）。
func ScrubTag(planID string) string { return tagScrub + planID }

// IsScrub 看快照是不是源文件检查的临时快照。
func IsScrub(tags []string) bool {
	for _, t := range tags {
		if strings.HasPrefix(t, tagScrub) {
			return true
		}
	}
	return false
}

// PlanOf 从快照的标签里取任务 ID，没有时返回空串。
func PlanOf(tags []string) string {
	for _, t := range tags {
		if id, ok := strings.CutPrefix(t, tagPlan); ok {
			return id
		}
	}
	return ""
}

// Options 是加在每条命令上的仓库选项（docs/03 §1.5、§3.2）。零值表示用 restic 的默认值。
type Options struct {
	LimitUploadKiB   int
	LimitDownloadKiB int
	PackSizeMiB      int
	// Connections 加成 -o s3.connections 或 -o rclone.connections，取决于 Backend
	Connections int
	// Backend 是 "s3" 或 "rclone"
	Backend string
	// S3Region、S3BucketLookup 只用于 s3
	S3Region       string
	S3BucketLookup string
	// RcloneProgram 是 rclone 的可执行文件，只用于 rclone
	RcloneProgram string
}

// Args 返回加在每条命令上的全局参数（测试里直接启动 restic 时用）。
func (o Options) Args() []string { return o.args() }

// args 生成全局参数。选项名已用 restic 0.20.0 的 `restic options` 核对（docs/03 §1.5 “M1 核对”）。
func (o Options) args() []string {
	var a []string
	if o.LimitUploadKiB > 0 {
		a = append(a, "--limit-upload", strconv.Itoa(o.LimitUploadKiB))
	}
	if o.LimitDownloadKiB > 0 {
		a = append(a, "--limit-download", strconv.Itoa(o.LimitDownloadKiB))
	}
	if o.PackSizeMiB > 0 {
		a = append(a, "--pack-size", strconv.Itoa(o.PackSizeMiB))
	}
	opt := func(k, v string) { a = append(a, "-o", k+"="+v) }
	switch o.Backend {
	case "s3":
		if o.Connections > 0 {
			opt("s3.connections", strconv.Itoa(o.Connections))
		}
		if o.S3Region != "" {
			opt("s3.region", o.S3Region)
		}
		if o.S3BucketLookup != "" {
			opt("s3.bucket-lookup", o.S3BucketLookup)
		}
	case "rclone":
		if o.Connections > 0 {
			opt("rclone.connections", strconv.Itoa(o.Connections))
		}
		if o.RcloneProgram != "" {
			opt("rclone.program", o.RcloneProgram)
		}
	}
	return a
}

// Repo 是一个仓库的调用入口：环境和选项固定，每个方法对应一条命令（docs/03 §1.5）。
type Repo struct {
	Runner *Runner
	Env    Env
	Opts   Options
}

func (r *Repo) run(ctx context.Context, args []string, onStdout Handler) error {
	return r.Runner.Run(ctx, r.Env, append(r.Opts.args(), args...), onStdout)
}

// runJSON 执行输出单个 JSON 文档的命令（snapshots、stats、forget），解析到 v。
func (r *Repo) runJSON(ctx context.Context, args []string, v any) error {
	var buf bytes.Buffer
	err := r.run(ctx, args, func(line []byte) error {
		buf.Write(line)
		buf.WriteByte('\n')
		return nil
	})
	if err != nil {
		return err
	}
	return decodeJSON(&buf, v)
}

// Probe 检查仓库是否存在、密码是否正确（restic cat config）。
// 返回 nil：仓库存在、密码正确；ExitNoRepo：可以连接，这里还没有仓库；ExitWrongPass：密码不对（docs/03 §3.1）。
func (r *Repo) Probe(ctx context.Context) error {
	return r.run(ctx, []string{"cat", "config"}, nil)
}

// RepoConfig 是 restic cat config 的输出。
type RepoConfig struct {
	Version int    `json:"version"`
	ID      string `json:"id"`
}

// Config 读取仓库的配置（restic cat config）。退出码的含义同 Probe：10 是没有仓库，12 是密码不对。
func (r *Repo) Config(ctx context.Context) (*RepoConfig, error) {
	var c RepoConfig
	if err := r.runJSON(ctx, []string{"cat", "config"}, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// Init 初始化仓库，返回 restic 的仓库 ID。
func (r *Repo) Init(ctx context.Context) (string, error) {
	var id string
	err := r.run(ctx, []string{"init"}, func(line []byte) error {
		if messageType(line) == "initialized" {
			var m Initialized
			if err := json.Unmarshal(line, &m); err == nil {
				id = m.ID
			}
		}
		return nil
	})
	return id, err
}

// BackupRequest 是一次 backup 的参数。
type BackupRequest struct {
	Host     string
	Tags     []string
	Paths    []string
	Excludes []string
	// ExcludeCaches、OneFileSystem、IgnoreInode 是任务的三个选项（docs/03 §4.1）
	ExcludeCaches bool
	OneFileSystem bool
	IgnoreInode   bool
	// Force 重新读取全部文件，不沿用上一个快照（源文件检查，docs/05 §14.3）
	Force bool
	// Progress 每秒最多调用一次；FileError 在单个文件读不了时调用。都可以为空
	Progress  func(BackupStatus)
	FileError func(FileError)
}

// Backup 执行 restic backup，返回汇总。退出码 3（部分文件读不了）时同时返回汇总和 *Error{Code: 3}。
func (r *Repo) Backup(ctx context.Context, req BackupRequest) (*BackupSummary, error) {
	if len(req.Paths) == 0 {
		return nil, fmt.Errorf("backup: no paths")
	}
	args := []string{"backup"}
	if req.Host != "" {
		args = append(args, "--host", req.Host)
	}
	for _, t := range req.Tags {
		args = append(args, "--tag", t)
	}
	for _, e := range req.Excludes {
		args = append(args, "--exclude", e)
	}
	if req.ExcludeCaches {
		args = append(args, "--exclude-caches")
	}
	if req.OneFileSystem {
		args = append(args, "--one-file-system")
	}
	if req.IgnoreInode {
		args = append(args, "--ignore-inode")
	}
	if req.Force {
		args = append(args, "--force")
	}
	// 路径放在 -- 之后，以 - 开头的目录名不会被当成参数
	args = append(args, "--")
	args = append(args, req.Paths...)

	var summary *BackupSummary
	runner := *r.Runner
	if req.FileError != nil {
		prev := runner.Stderr
		runner.Stderr = func(line string) {
			if fe, ok := parseFileError(line); ok {
				req.FileError(fe)
				return
			}
			if prev != nil {
				prev(line)
			}
		}
	}
	err := runner.Run(ctx, r.Env, append(r.Opts.args(), args...), func(line []byte) error {
		switch messageType(line) {
		case "status":
			if req.Progress != nil {
				var s BackupStatus
				if json.Unmarshal(line, &s) == nil {
					req.Progress(s)
				}
			}
		case "summary":
			var s BackupSummary
			if err := json.Unmarshal(line, &s); err != nil {
				return fmt.Errorf("parse backup summary: %w", err)
			}
			summary = &s
		}
		return nil
	})
	return summary, err
}

// parseFileError 解析标准错误里的 error 消息（单个文件读不了）。
func parseFileError(line string) (FileError, bool) {
	if !strings.HasPrefix(line, "{") {
		return FileError{}, false
	}
	b := []byte(line)
	if messageType(b) != "error" {
		return FileError{}, false
	}
	var fe FileError
	if json.Unmarshal(b, &fe) != nil {
		return FileError{}, false
	}
	return fe, true
}

// SnapshotFilter 筛选快照。都为空时返回全部。
type SnapshotFilter struct {
	Tags []string
	Host string
}

func (f SnapshotFilter) args() []string {
	var a []string
	if len(f.Tags) > 0 {
		// 多个 --tag 是“或”，一个 --tag 里逗号分隔是“且”，这里要的是“且”
		a = append(a, "--tag", strings.Join(f.Tags, ","))
	}
	if f.Host != "" {
		a = append(a, "--host", f.Host)
	}
	return a
}

// Snapshots 列出快照。
func (r *Repo) Snapshots(ctx context.Context, f SnapshotFilter) ([]Snapshot, error) {
	var out []Snapshot
	if err := r.runJSON(ctx, append([]string{"snapshots"}, f.args()...), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []Snapshot{}
	}
	return out, nil
}

// Stats 返回仓库的占用空间和快照数。
func (r *Repo) Stats(ctx context.Context) (*Stats, error) {
	var s Stats
	if err := r.runJSON(ctx, []string{"stats", "--mode", "raw-data"}, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Retention 是保留策略（docs/03 §4.3）。全部为 0 表示不清理。
type Retention struct {
	Last, Hourly, Daily, Weekly, Monthly, Yearly int
}

func (k Retention) Empty() bool { return k == Retention{} }

func (k Retention) args() []string {
	var a []string
	add := func(flag string, n int) {
		if n > 0 {
			a = append(a, flag, strconv.Itoa(n))
		}
	}
	add("--keep-last", k.Last)
	add("--keep-hourly", k.Hourly)
	add("--keep-daily", k.Daily)
	add("--keep-weekly", k.Weekly)
	add("--keep-monthly", k.Monthly)
	add("--keep-yearly", k.Yearly)
	return a
}

// ForgetPlan 对一个任务的快照应用保留策略：只筛出带 eb-plan-<任务 ID> 的快照，当作一组，
// 锁定的（eb-keep）总是保留（docs/03 §4.3）。返回被删除的快照。
func (r *Repo) ForgetPlan(ctx context.Context, planID string, keep Retention) ([]Snapshot, error) {
	if keep.Empty() {
		return nil, nil
	}
	args := append([]string{"forget", "--tag", PlanTag(planID), "--group-by", "", "--keep-tag", TagKeep}, keep.args()...)
	var groups []ForgetGroup
	if err := r.runJSON(ctx, args, &groups); err != nil {
		return nil, err
	}
	var removed []Snapshot
	for _, g := range groups {
		removed = append(removed, g.Remove...)
	}
	return removed, nil
}

// Forget 删除指定的快照（只删记录，空间由 prune 回收）。prune 为 true 时同时回收（自检用）。
func (r *Repo) Forget(ctx context.Context, ids []string, prune bool) error {
	args := []string{"forget"}
	if prune {
		args = append(args, "--prune")
	}
	args = append(args, "--")
	args = append(args, ids...)
	return r.run(ctx, args, nil)
}

// Tag 给快照加或去掉一个标签，返回新的快照 ID：restic 改标签时会生成新的快照记录（docs/03 §4.3）。
func (r *Repo) Tag(ctx context.Context, id, tag string, add bool) (string, error) {
	flag := "--remove"
	if add {
		flag = "--add"
	}
	newID := id
	err := r.run(ctx, []string{"tag", flag, tag, "--", id}, func(line []byte) error {
		if messageType(line) == "changed" {
			var c TagChanged
			if json.Unmarshal(line, &c) == nil && c.NewSnapshotID != "" {
				newID = c.NewSnapshotID
			}
		}
		return nil
	})
	return newID, err
}

// Diff 比较两个快照，返回有变化的各项（restic diff --json）。统计消息不需要，忽略。
func (r *Repo) Diff(ctx context.Context, from, to string) ([]Change, error) {
	changes := []Change{}
	err := r.run(ctx, []string{"diff", "--", from, to}, func(line []byte) error {
		if messageType(line) == "change" {
			var c Change
			if err := json.Unmarshal(line, &c); err != nil {
				return fmt.Errorf("parse diff change: %w", err)
			}
			changes = append(changes, c)
		}
		return nil
	})
	return changes, err
}

// Nodes 列出快照里的文件（restic ls --json），只把 want 里的路径交给 f。快照很大时输出很长，逐行处理，不全部留在内存里。
// 不用 ls 的路径参数筛选：路径多时命令行会超长。
func (r *Repo) Nodes(ctx context.Context, snapshotID string, want map[string]bool, f func(Node)) error {
	return r.run(ctx, []string{"ls", "--", snapshotID}, func(line []byte) error {
		if messageType(line) != "node" {
			return nil
		}
		var n Node
		if json.Unmarshal(line, &n) == nil && want[n.Path] {
			f(n)
		}
		return nil
	})
}

// RestoreRequest 是一次 restore 的参数。
type RestoreRequest struct {
	SnapshotID string
	Target     string
	Verify     bool
	// Include 只恢复这些路径；为空时恢复整个快照
	Include  []string
	Progress func(RestoreStatus)
}

// Restore 执行 restic restore，返回汇总。
func (r *Repo) Restore(ctx context.Context, req RestoreRequest) (*RestoreSummary, error) {
	args := []string{"restore", "--target", req.Target}
	if req.Verify {
		args = append(args, "--verify")
	}
	for _, p := range req.Include {
		args = append(args, "--include", p)
	}
	args = append(args, "--", req.SnapshotID)
	var summary *RestoreSummary
	err := r.run(ctx, args, func(line []byte) error {
		switch messageType(line) {
		case "status":
			if req.Progress != nil {
				var s RestoreStatus
				if json.Unmarshal(line, &s) == nil {
					req.Progress(s)
				}
			}
		case "summary":
			var s RestoreSummary
			if err := json.Unmarshal(line, &s); err != nil {
				return fmt.Errorf("parse restore summary: %w", err)
			}
			summary = &s
		}
		return nil
	})
	return summary, err
}

// 压缩包格式（restic dump --archive）
const (
	ArchiveZip = "zip"
	ArchiveTar = "tar"
)

// Dump 把快照里的全部文件打成一个压缩包写到 w（restic dump --archive <format> <快照> /）。
// 包里的路径与快照里的一致（sources/photos/...）。
func (r *Repo) Dump(ctx context.Context, snapshotID, format string, w io.Writer) error {
	if format != ArchiveZip && format != ArchiveTar {
		return fmt.Errorf("dump: unknown archive format %q", format)
	}
	return r.Runner.Stream(ctx, r.Env, append(r.Opts.args(), "dump", "--archive", format, "--", snapshotID, "/"), w)
}

// DumpFile 把快照里的一个文件原样写到 w（restic dump <快照> <路径>），预览源文件检查报告的文件时用。
func (r *Repo) DumpFile(ctx context.Context, snapshotID, file string, w io.Writer) error {
	return r.Runner.Stream(ctx, r.Env, append(r.Opts.args(), "dump", "--", snapshotID, file), w)
}

// Check 校验仓库。readPercent 大于 0 时抽样读取这个比例的数据包（--read-data-subset）。
func (r *Repo) Check(ctx context.Context, readPercent int) (*CheckSummary, error) {
	args := []string{"check"}
	if readPercent > 0 {
		args = append(args, "--read-data-subset", strconv.Itoa(readPercent)+"%")
	}
	var summary *CheckSummary
	err := r.run(ctx, args, func(line []byte) error {
		if messageType(line) == "summary" {
			var s CheckSummary
			if json.Unmarshal(line, &s) == nil {
				summary = &s
			}
		}
		return nil
	})
	return summary, err
}

// Prune 回收已删除快照占用的空间。
func (r *Repo) Prune(ctx context.Context) (*PruneSummary, error) {
	var summary *PruneSummary
	err := r.run(ctx, []string{"prune"}, func(line []byte) error {
		if messageType(line) == "summary" {
			var s PruneSummary
			if json.Unmarshal(line, &s) == nil {
				summary = &s
			}
		}
		return nil
	})
	return summary, err
}

// Unlock 清除过期的锁，不清除还在使用的锁。
func (r *Repo) Unlock(ctx context.Context) error {
	return r.run(ctx, []string{"unlock"}, nil)
}

// RetryLocked 执行 f；restic 加锁失败（退出码 11）时先执行一次 unlock（只清除过期的锁），再重试一次（docs/03 §1.3）。
// 还在使用的锁 unlock 不会清除，重试照样失败，返回第二次的错误。logf 写运行日志，可以为空。
func (r *Repo) RetryLocked(ctx context.Context, logf func(format string, args ...any), f func() error) error {
	err := f()
	if ExitCode(err) != ExitLockFailed || ctx.Err() != nil {
		return err
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	logf("the repository is locked; removing stale locks and retrying once")
	if uerr := r.Unlock(ctx); uerr != nil {
		logf("unlock failed: %v", uerr)
		return err
	}
	return f()
}
