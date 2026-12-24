package restic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// 测试用的假 restic：同一个测试二进制，带 EB_FAKE_RESTIC=<样本名> 运行时，把 testdata 里的
// <样本名>.stdout、<样本名>.stderr 原样输出，按 exit-codes.txt 里记的退出码退出。
// 这样解析和退出码的处理都走真实的子进程和管道，样本是 restic 0.20.0 的真实输出（testdata/version.txt）。
func TestMain(m *testing.M) {
	if name := os.Getenv("EB_FAKE_RESTIC"); name != "" {
		os.Exit(fakeRestic(name))
	}
	os.Exit(m.Run())
}

func fakeRestic(name string) int {
	dir := os.Getenv("EB_FAKE_DIR")
	// 把收到的参数和环境变量写下来，测试里检查命令行和环境
	if f := os.Getenv("EB_FAKE_ARGS"); f != "" {
		_ = os.WriteFile(f, []byte(strings.Join(os.Args[1:], "\n")+"\n--env--\n"+strings.Join(os.Environ(), "\n")), 0o600)
	}
	if name == "sleep" {
		time.Sleep(time.Minute)
		return 0
	}
	if name == "dump-endless" {
		// 一直输出，直到管道被关闭（下载的客户端断开）
		buf := make([]byte, 64*1024)
		for {
			if _, err := os.Stdout.Write(buf); err != nil {
				return 1
			}
		}
	}
	out, _ := os.ReadFile(filepath.Join(dir, name+".stdout"))
	errOut, _ := os.ReadFile(filepath.Join(dir, name+".stderr"))
	os.Stdout.Write(out)
	os.Stderr.Write(errOut)
	codes, _ := os.ReadFile(filepath.Join(dir, "exit-codes.txt"))
	for _, line := range strings.Split(string(codes), "\n") {
		if n, c, ok := strings.Cut(line, ": "); ok && n == name {
			var code int
			fmt.Sscanf(strings.TrimSpace(c), "%d", &code)
			return code
		}
	}
	return 0
}

// fakeRepo 返回一个运行假 restic 的 Repo，sample 是 testdata 里的样本名。
func fakeRepo(t *testing.T, sample string) (*Repo, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	td, _ := filepath.Abs("testdata")
	argsFile := filepath.Join(t.TempDir(), "args")
	home := t.TempDir()
	return &Repo{
		Runner: &Runner{Path: exe},
		Env: Env{
			Repository: "rclone:eb:backups/photos", Password: "repo-pass-1", Home: home, TmpDir: home,
			Extra: map[string]string{"EB_FAKE_RESTIC": sample, "EB_FAKE_DIR": td, "EB_FAKE_ARGS": argsFile},
		},
	}, argsFile
}

func readArgs(t *testing.T, f string) (args, env []string) {
	t.Helper()
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	a, e, _ := strings.Cut(string(b), "\n--env--\n")
	return strings.Split(strings.TrimSpace(a), "\n"), strings.Split(e, "\n")
}

func TestProbeExitCodes(t *testing.T) {
	ctx := context.Background()
	for sample, want := range map[string]int{"cat-config": -1, "cat-config-norepo": ExitNoRepo, "cat-config-wrongpass": ExitWrongPass} {
		r, _ := fakeRepo(t, sample)
		err := r.Probe(ctx)
		if want == -1 {
			if err != nil {
				t.Errorf("%s: %v", sample, err)
			}
			continue
		}
		if ExitCode(err) != want {
			t.Errorf("%s: exit %d (%v), want %d", sample, ExitCode(err), err, want)
		}
	}
	// exit_error 的 message 作为失败原因，不写进标准错误的日志
	r, _ := fakeRepo(t, "cat-config-wrongpass")
	var logged []string
	r.Runner.Stderr = func(l string) { logged = append(logged, l) }
	err := r.Probe(ctx)
	if !strings.Contains(err.Error(), "wrong password or no key found") || len(logged) != 0 {
		t.Fatalf("err %v, logged %q", err, logged)
	}
}

func TestBackupParsesProgressAndSummary(t *testing.T) {
	r, argsFile := fakeRepo(t, "backup-first")
	r.Opts = Options{Backend: "rclone", Connections: 2, PackSizeMiB: 64, LimitUploadKiB: 1024, RcloneProgram: "/usr/local/bin/rclone"}
	var progress []BackupStatus
	s, err := r.Backup(context.Background(), BackupRequest{
		Host: "eb-sample", Tags: []string{PlanTag("p1")}, Paths: []string{"/sources/photos", "-odd-name"},
		Excludes: []string{"*.tmp"}, ExcludeCaches: true, Progress: func(b BackupStatus) { progress = append(progress, b) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(progress) != 3 || progress[0].TotalBytes != 600000019 || len(progress[0].CurrentFiles) != 2 ||
		progress[2].FilesDone != 4 || progress[2].PercentDone < 0.9 {
		t.Fatalf("progress %+v", progress)
	}
	if s == nil || s.FilesNew != 5 || s.DataAdded != 600028391 || s.TotalBytesProcessed != 600000019 ||
		!strings.HasPrefix(s.SnapshotID, "5e835aeb") || s.BackupStart.IsZero() {
		t.Fatalf("summary %+v", s)
	}

	args, env := readArgs(t, argsFile)
	want := []string{"--json", "--limit-upload", "1024", "--pack-size", "64", "-o", "rclone.connections=2",
		"-o", "rclone.program=/usr/local/bin/rclone", "backup", "--host", "eb-sample", "--tag", "eb-plan-p1",
		"--exclude", "*.tmp", "--exclude-caches", "--", "/sources/photos", "-odd-name"}
	if !slices.Equal(args, want) {
		t.Fatalf("args\n got %q\nwant %q", args, want)
	}
	// 密码只在环境变量里，不在命令行；主进程的环境不带给子进程
	if slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "repo-pass-1") }) {
		t.Fatal("password on the command line")
	}
	if !slices.Contains(env, "RESTIC_PASSWORD=repo-pass-1") || !slices.Contains(env, "RESTIC_REPOSITORY=rclone:eb:backups/photos") ||
		!slices.Contains(env, "RESTIC_PROGRESS_FPS=1") {
		t.Fatalf("env %q", env)
	}
}

func TestEnvDoesNotInheritSecrets(t *testing.T) {
	t.Setenv("EASYBACKUP_MASTER_KEY", "bWFzdGVyLWtleQ==")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "from-the-parent")
	r, argsFile := fakeRepo(t, "cat-config")
	if err := r.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, env := readArgs(t, argsFile)
	for _, e := range env {
		if strings.Contains(e, "EASYBACKUP_MASTER_KEY") || strings.Contains(e, "from-the-parent") {
			t.Fatalf("leaked %q", e)
		}
	}
}

func TestPartialBackup(t *testing.T) {
	r, _ := fakeRepo(t, "backup-partial")
	var fileErrors []FileError
	var logged []string
	r.Runner.Stderr = func(l string) { logged = append(logged, l) }
	s, err := r.Backup(context.Background(), BackupRequest{
		Paths: []string{"/src"}, FileError: func(fe FileError) { fileErrors = append(fileErrors, fe) },
	})
	// 退出码 3：快照照常生成，同时返回汇总和 *Error（docs/03 §1.3）
	if ExitCode(err) != ExitPartial || s == nil || s.SnapshotID == "" {
		t.Fatalf("err %v, summary %+v", err, s)
	}
	if !strings.Contains(err.Error(), "at least one source file could not be read") {
		t.Fatalf("message %v", err)
	}
	if len(fileErrors) != 3 || fileErrors[1].Item != "/src/locked.txt" || fileErrors[1].During != "archival" ||
		!strings.Contains(fileErrors[1].Error.Message, "permission denied") {
		t.Fatalf("file errors %+v", fileErrors)
	}
	if len(logged) != 0 {
		t.Fatalf("file errors should go to the FileError callback, not the log: %q", logged)
	}
}

func TestSnapshotsStatsForget(t *testing.T) {
	ctx := context.Background()
	r, argsFile := fakeRepo(t, "snapshots")
	snaps, err := r.Snapshots(ctx, SnapshotFilter{Tags: []string{PlanTag("p1"), TagKeep}})
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 2 || snaps[0].Hostname != "eb-sample" || PlanOf(snaps[0].Tags) != "p1" ||
		snaps[0].Paths[0] != "/sources/photos" || snaps[0].Summary == nil || snaps[0].Summary.FilesNew != 5 || len(snaps[0].ShortID) != 8 {
		t.Fatalf("snapshots %+v", snaps)
	}
	args, _ := readArgs(t, argsFile)
	// 多个标签要同时满足，写在一个 --tag 里
	if !slices.Equal(args, []string{"--json", "snapshots", "--tag", "eb-plan-p1,eb-keep"}) {
		t.Fatalf("args %q", args)
	}

	r, _ = fakeRepo(t, "stats")
	st, err := r.Stats(ctx)
	if err != nil || st.TotalSize == 0 || st.SnapshotsCount != 2 {
		t.Fatalf("stats %+v %v", st, err)
	}

	r, argsFile = fakeRepo(t, "forget")
	removed, err := r.ForgetPlan(ctx, "p1", Retention{Last: 1})
	if err != nil || len(removed) != 1 || removed[0].ID == "" {
		t.Fatalf("forget %+v %v", removed, err)
	}
	args, _ = readArgs(t, argsFile)
	if !slices.Equal(args, []string{"--json", "forget", "--tag", "eb-plan-p1", "--group-by", "", "--keep-tag", "eb-keep", "--keep-last", "1"}) {
		t.Fatalf("forget args %q", args)
	}
	// 保留策略全空表示不清理，不调用 restic
	r, argsFile = fakeRepo(t, "forget")
	if removed, err := r.ForgetPlan(ctx, "p1", Retention{}); err != nil || removed != nil {
		t.Fatal("empty retention should be a no-op")
	}
	if _, err := os.Stat(argsFile); err == nil {
		t.Fatal("restic was called for an empty retention")
	}
}

func TestOtherCommands(t *testing.T) {
	ctx := context.Background()
	r, _ := fakeRepo(t, "init")
	if id, err := r.Init(ctx); err != nil || len(id) != 64 {
		t.Fatalf("init %q %v", id, err)
	}
	r, _ = fakeRepo(t, "cat-config")
	if c, err := r.Config(ctx); err != nil || c.Version != 2 || len(c.ID) != 64 {
		t.Fatalf("config %+v %v", c, err)
	}
	r, argsFile := fakeRepo(t, "tag-add")
	newID, err := r.Tag(ctx, "2ff3ffac", TagKeep, true)
	if err != nil || !strings.HasPrefix(newID, "fdd5494b") {
		t.Fatalf("tag %q %v", newID, err)
	}
	if args, _ := readArgs(t, argsFile); !slices.Equal(args, []string{"--json", "tag", "--add", "eb-keep", "--", "2ff3ffac"}) {
		t.Fatalf("tag args %q", args)
	}
	r, argsFile = fakeRepo(t, "restore")
	var progress int
	rs, err := r.Restore(ctx, RestoreRequest{SnapshotID: "latest", Target: "/restore/r1", Verify: true, Progress: func(RestoreStatus) { progress++ }})
	if err != nil || rs.FilesRestored != 8 || rs.BytesRestored != 600000027 || progress != 1 {
		t.Fatalf("restore %+v %v progress=%d", rs, err, progress)
	}
	if args, _ := readArgs(t, argsFile); !slices.Equal(args, []string{"--json", "restore", "--target", "/restore/r1", "--verify", "--", "latest"}) {
		t.Fatalf("restore args %q", args)
	}
	r, argsFile = fakeRepo(t, "check-subset")
	cs, err := r.Check(ctx, 10)
	if err != nil || cs == nil || cs.NumErrors != 0 {
		t.Fatalf("check %+v %v", cs, err)
	}
	if args, _ := readArgs(t, argsFile); !slices.Equal(args, []string{"--json", "check", "--read-data-subset", "10%"}) {
		t.Fatalf("check args %q", args)
	}
	r, _ = fakeRepo(t, "prune")
	if ps, err := r.Prune(ctx); err != nil || ps == nil || ps.Bytes.Total == 0 {
		t.Fatalf("prune %+v %v", ps, err)
	}
	r, _ = fakeRepo(t, "snapshots-norepo")
	if _, err := r.Snapshots(ctx, SnapshotFilter{}); ExitCode(err) != ExitNoRepo {
		t.Fatalf("snapshots without repo: %v", err)
	}
}

// 源文件检查（docs/05 §14）：样本里 sub/b.txt 改了 1 个字节、修改时间改了回去（疑似损坏），a.txt 正常修改过。
// 在 Linux 上改内容会改 ctime，restic 只标 M、不标 ?，所以要自己比较大小和修改时间（docs/05 §14.2）。
func TestScrubCommands(t *testing.T) {
	ctx := context.Background()
	r, argsFile := fakeRepo(t, "backup-first")
	if _, err := r.Backup(ctx, BackupRequest{Host: "eb-sample#scrub", Tags: []string{ScrubTag("p1")}, Paths: []string{"/sources/photos"}, Force: true}); err != nil {
		t.Fatal(err)
	}
	if args, _ := readArgs(t, argsFile); !slices.Equal(args, []string{"--json", "backup", "--host", "eb-sample#scrub", "--tag", "eb-scrub-p1", "--force", "--", "/sources/photos"}) {
		t.Fatalf("backup args %q", args)
	}
	if !IsScrub([]string{"eb-scrub-p1"}) || IsScrub([]string{"eb-plan-p1", TagKeep}) {
		t.Fatal("IsScrub")
	}

	r, argsFile = fakeRepo(t, "diff")
	changes, err := r.Diff(ctx, "1d9f8a31", "46e2ba08")
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 2 || changes[0].Path != "/sources/photos/a.txt" || changes[1].Path != "/sources/photos/sub/b.txt" || changes[1].Modifier != "M" {
		t.Fatalf("changes %+v", changes)
	}
	if args, _ := readArgs(t, argsFile); !slices.Equal(args, []string{"--json", "diff", "--", "1d9f8a31", "46e2ba08"}) {
		t.Fatalf("diff args %q", args)
	}

	want := map[string]bool{"/sources/photos/a.txt": true, "/sources/photos/sub/b.txt": true}
	read := func(sample string) map[string]Node {
		r, _ := fakeRepo(t, sample)
		got := map[string]Node{}
		if err := r.Nodes(ctx, "x", want, func(n Node) { got[n.Path] = n }); err != nil {
			t.Fatal(err)
		}
		return got
	}
	base, scrub := read("ls-base"), read("ls")
	if len(base) != 2 || len(scrub) != 2 {
		t.Fatalf("nodes %+v %+v", base, scrub)
	}
	a, b := "/sources/photos/a.txt", "/sources/photos/sub/b.txt"
	if base[b].Size != 6 || base[b].Size != scrub[b].Size || !base[b].Mtime.Equal(scrub[b].Mtime) || base[b].Mtime.IsZero() {
		t.Fatalf("b.txt %+v %+v", base[b], scrub[b])
	}
	if base[a].Mtime.Equal(scrub[a].Mtime) || base[a].Size == scrub[a].Size {
		t.Fatalf("a.txt was modified normally: %+v %+v", base[a], scrub[a])
	}
}

func TestDump(t *testing.T) {
	ctx := context.Background()
	r, argsFile := fakeRepo(t, "dump")
	var out strings.Builder
	if err := r.Dump(ctx, "2ff3ffac", ArchiveZip, &out); err != nil {
		t.Fatal(err)
	}
	// 标准输出原样写出，不按行处理
	if want, _ := os.ReadFile(filepath.Join("testdata", "dump.stdout")); out.String() != string(want) {
		t.Fatalf("output %q", out.String())
	}
	if args, _ := readArgs(t, argsFile); !slices.Equal(args, []string{"--json", "dump", "--archive", "zip", "--", "2ff3ffac", "/"}) {
		t.Fatalf("dump args %q", args)
	}
	r, argsFile = fakeRepo(t, "dump")
	if err := r.DumpFile(ctx, "2ff3ffac", "/sources/photos/a.jpg", io.Discard); err != nil {
		t.Fatal(err)
	}
	if args, _ := readArgs(t, argsFile); !slices.Equal(args, []string{"--json", "dump", "--", "2ff3ffac", "/sources/photos/a.jpg"}) {
		t.Fatalf("dump file args %q", args)
	}
	if err := r.Dump(ctx, "2ff3ffac", "rar", &out); err == nil {
		t.Fatal("unknown format accepted")
	}

	r, _ = fakeRepo(t, "dump-missing")
	if err := r.Dump(ctx, "0123456789", ArchiveTar, io.Discard); ExitCode(err) != 1 || !strings.Contains(err.Error(), "failed to find snapshot") {
		t.Fatalf("missing snapshot: %v", err)
	}

	// 写出错（客户端断开）时结束 restic，返回写入的错误
	r, _ = fakeRepo(t, "dump-endless")
	errGone := errors.New("client gone")
	start := time.Now()
	err := r.Dump(ctx, "2ff3ffac", ArchiveZip, &failAfter{n: 1 << 20, err: errGone})
	if !errors.Is(err, errGone) || time.Since(start) > 10*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}

// failAfter 写满 n 字节后返回 err。
type failAfter struct {
	n   int
	err error
}

func (f *failAfter) Write(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, f.err
	}
	f.n -= len(p)
	return len(p), nil
}

func TestS3Options(t *testing.T) {
	o := Options{Backend: "s3", Connections: 8, S3Region: "oss-cn-hangzhou", S3BucketLookup: "dns", LimitDownloadKiB: 512}
	want := []string{"--limit-download", "512", "-o", "s3.connections=8", "-o", "s3.region=oss-cn-hangzhou", "-o", "s3.bucket-lookup=dns"}
	if got := o.args(); !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
	if got := (Options{}).args(); len(got) != 0 {
		t.Fatalf("defaults should add nothing: %q", got)
	}
}

func TestCancel(t *testing.T) {
	r, _ := fakeRepo(t, "sleep")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	start := time.Now()
	err := r.Probe(ctx)
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("err %v", err)
	}
	// Windows 上直接结束进程；Linux 上发 SIGINT，假 restic 没有处理它，也会立即退出
	if time.Since(start) > 10*time.Second {
		t.Fatalf("cancel took %v on %s", time.Since(start), runtime.GOOS)
	}
}

func TestStartFailure(t *testing.T) {
	r := &Repo{Runner: &Runner{Path: filepath.Join(t.TempDir(), "no-such-restic")}, Env: Env{Home: t.TempDir()}}
	err := r.Probe(context.Background())
	// 启动失败不是 restic 的退出码，调用方不能把它当成“仓库不存在”之类
	if err == nil || ExitCode(err) != -1 || !strings.Contains(err.Error(), "start restic") {
		t.Fatalf("err %v", err)
	}
}

// rclone 类存储失败时，具体原因在 rclone 写到标准错误的那一行，要附在失败原因里（docs/03 §2.4）
func TestRcloneFailureReason(t *testing.T) {
	for sample, want := range map[string]string{
		"cat-config-rclone-401":     "401 Unauthorized",
		"cat-config-rclone-refused": "actively refused",
		"cat-config-s3-denied":      "Access Denied",
	} {
		r, _ := fakeRepo(t, sample)
		err := r.Probe(context.Background())
		if ExitCode(err) != ExitFailure || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", sample, err)
		}
		if strings.Contains(err.Error(), "2026/12/15") {
			t.Errorf("%s: rclone timestamp kept: %v", sample, err)
		}
	}
}
