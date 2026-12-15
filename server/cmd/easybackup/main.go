// Command easybackup 是 EasyBackup 的服务端（docs/02 §7）。
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // 时区不依赖镜像里的 tzdata

	"golang.org/x/term"

	"easybackup/internal/auth"
	"easybackup/internal/config"
	"easybackup/internal/db"
	"easybackup/internal/engine"
	"easybackup/internal/events"
	"easybackup/internal/httpapi"
	"easybackup/internal/logging"
	"easybackup/internal/notify"
	"easybackup/internal/plan"
	"easybackup/internal/repository"
	"easybackup/internal/restic"
	"easybackup/internal/scheduler"
	"easybackup/internal/secrets"
	"easybackup/internal/storage"
	"easybackup/internal/version"
)

const usage = `usage: easybackup <command>

commands:
  serve                     启动服务（默认）
  healthcheck               供 Docker HEALTHCHECK 调用
  setup-code                显示初始化码
  reset-password            重置管理员的密码，并注销全部会话
  version                   显示版本号`

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "healthcheck":
		err = healthcheck()
	case "setup-code":
		err = setupCode()
	case "reset-password":
		err = resetPassword()
	case "version":
		fmt.Println(version.Version)
	case "-h", "--help", "help":
		fmt.Println(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n%s\n", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "easybackup:", err)
		os.Exit(1)
	}
}

func serve() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	sec := &logging.Secrets{}
	log := logging.New(os.Stdout, cfg.LogLevel, sec)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 目录不可写时启动就说清楚，否则数据库和 restic 的报错难懂
	for _, d := range []struct{ name, path string }{{"data", cfg.DataDir}, {"cache", cfg.CacheDir}} {
		if err := checkWritable(d.path); err != nil {
			return fmt.Errorf("%s directory %s is not writable by uid %d gid %d: %w", d.name, d.path, os.Getuid(), os.Getgid(), err)
		}
	}

	database, err := db.Open(ctx, cfg.DBPath(), log)
	if err != nil {
		return err
	}
	defer database.Close()

	store, err := secrets.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	masterKey, keySource, err := store.MasterKey(cfg.MasterKey, cfg.MasterKeyFile)
	if err != nil {
		return fmt.Errorf("master key: %w", err)
	}
	box, err := secrets.NewBox(masterKey)
	if err != nil {
		return err
	}
	log.Info("master key loaded", "source", keySource)
	if keySource == secrets.SourceGenerated {
		log.Warn("a new master key was generated; back up the data directory together with each repository's recovery kit",
			"file", store.Path("master.key"))
	}

	authSvc := auth.NewService(database, store, log)
	code, err := authSvc.Init(ctx)
	if err != nil {
		return err
	}
	if code != "" {
		printSetupBanner(os.Stdout, code, cfg.HTTPPort)
		log.Info("setup required; the setup code is printed above and saved", "file", store.Path("setup-code"))
	}
	go authSvc.RunCleanup(ctx)

	engines := storage.Engines{Restic: cfg.Restic, Rclone: cfg.Rclone, RunDir: runDir(cfg.RunDir, log), CacheDir: cfg.CacheDir}
	runner := &restic.Runner{Path: cfg.Restic}
	storages := storage.NewService(database, box, sec, engines, runner, log)

	// 通知在操作结束后发出，停止时先等操作结束（下面的 eng.Wait），再等通知发完（发送有超时，重试的等待随 ctx 结束）
	notifier := notify.NewService(database, box, sec, log)
	defer notifier.Wait()

	broker := events.New()
	// 全局并发上限在系统设置里改（docs/03 §5.2），默认 1
	workers := 1
	_ = database.GetSetting(ctx, engine.SettingConcurrency, &workers)
	eng := engine.New(database, broker, sec, log, engine.Options{Workers: workers, LogDir: filepath.Join(cfg.DataDir, "logs", "runs")})

	instanceName := func(ctx context.Context) string {
		name := auth.DefaultInstanceName
		_ = database.GetSetting(ctx, auth.SettingInstanceName, &name)
		return name
	}
	notifier.InstanceName = instanceName
	repos := repository.NewService(database, box, sec, storages, eng, broker, log)
	repos.InstanceName = instanceName
	repos.ResticVersion, repos.RcloneVersion = engineVersion(ctx, cfg.Restic, "version"), engineVersion(ctx, cfg.Rclone, "version")
	log.Info("engines", "restic", repos.ResticVersion, "rclone", repos.RcloneVersion)

	// 计划按容器的 TZ 触发（docs/03 §5.1）。界面上的预览和下次运行时刻用同一个时区（httpapi 里同样解析 TZ）
	loc, err := time.LoadLocation(os.Getenv("TZ"))
	if err != nil || os.Getenv("TZ") == "" {
		loc = time.UTC
	}
	sched := scheduler.New(loc, log)
	plans := plan.NewService(database, repos, eng, sched, broker, log, cfg.SourceRoot)
	plans.InstanceName = instanceName
	plans.Notify = notifier
	// 一次任务运行结束、校验或清理失败时发通知（docs/03 §10.2）
	eng.OnFinish = notify.NewDispatcher(ctx, notifier, eng, loc).OnFinish
	if err := eng.Start(ctx); err != nil {
		return err
	}
	// 停止时 ctx 结束，运行中的操作收到取消信号（restic 收到中断信号后释放仓库锁，docs/03 §1.4）
	defer eng.Wait()
	if err := plans.LoadSchedules(ctx); err != nil {
		return err
	}
	repos.SetRoots(repository.Roots{Source: cfg.SourceRoot, Restore: cfg.RestoreRoot})
	repos.SetNextRun(sched.NextRun)
	if err := repos.LoadSchedules(ctx, sched.Set); err != nil {
		return err
	}
	// 运行记录和日志按保留天数清理（docs/03 §11）
	go eng.RunCleanup(ctx, func(ctx context.Context) int {
		days := engine.DefaultLogRetentionDays
		_ = database.GetSetting(ctx, engine.SettingLogRetentionDays, &days)
		return days
	})
	sched.Start()
	defer sched.Stop()

	server := httpapi.NewServer(httpapi.Deps{
		DB: database, Auth: authSvc, Storages: storages, Repos: repos, Plans: plans, Notify: notifier, Engine: eng, Events: broker, Log: log,
		SourceRoot: cfg.SourceRoot, RestoreRoot: cfg.RestoreRoot, Timezone: os.Getenv("TZ"),
		DataDir: cfg.DataDir, CacheDir: cfg.CacheDir, KeySource: string(keySource),
	})
	srv := &http.Server{
		Addr:              cfg.HTTPAddr(),
		Handler:           httpapi.NewRouter(server, cfg.TrustedProxies),
		ReadHeaderTimeout: 10 * time.Second,
		// 读取请求体的上限时间，防止慢速发送占住连接。请求体最大 1 MiB
		ReadTimeout: 30 * time.Second,
		IdleTimeout: 2 * time.Minute,
		// 不设 WriteTimeout：实时推送（SSE）是长时间的流式响应
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr, "version", version.Version)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// runDir 返回存放临时 rclone 配置的目录。compose 里 /run/easybackup 是 tmpfs；直接 docker run 没有挂载时，
// 改用 /tmp 下的目录（docs/02 §6）。
func runDir(dir string, log *slog.Logger) string {
	if err := checkWritable(dir); err == nil {
		return dir
	}
	fallback := filepath.Join(os.TempDir(), "easybackup-run")
	log.Warn("run dir is not writable, using fallback", "dir", dir, "fallback", fallback)
	return fallback
}

// engineVersion 返回 restic、rclone 的版本（第一行），写进恢复凭据和系统页。找不到时返回原因。
func engineVersion(ctx context.Context, path, arg string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, arg).Output() // #nosec G204 -- 固定的 restic、rclone 可执行文件
	if err != nil {
		return fmt.Sprintf("%s: %v", filepath.Base(path), err)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line)
}

// checkWritable 在目录中创建再删除一个临时文件。目录不存在时创建它。
func checkWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".easybackup-write-check-")
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

// healthcheck 供 Docker HEALTHCHECK 调用，由服务进程的 /healthz 检查数据库是否可写。
func healthcheck() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", cfg.HTTPPort))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: HTTP %d", resp.StatusCode)
	}
	return nil
}

// printSetupBanner 把初始化码直接打印到标准输出。日志会隐藏名为 setup_code 的字段，所以不经过日志。
func printSetupBanner(w io.Writer, code string, port int) {
	line := strings.Repeat("=", 64)
	fmt.Fprintf(w, "%s\nEasyBackup 尚未初始化。在浏览器中打开 http://<NAS 的地址>:%d ，输入初始化码：\n\n    %s-%s\n\n"+
		"找不到这段日志时，执行 docker exec easybackup easybackup setup-code 查看。\n%s\n", line, port, code[:4], code[4:], line)
}

func setupCode() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	store, err := secrets.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	code, err := store.SetupCode()
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no setup code: already set up, or the server has not started yet")
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s-%s\n", code[:4], code[4:])
	return nil
}

// resetPassword 供管理员忘记密码时使用：docker exec -it easybackup easybackup reset-password（docs/03 §9）。
// 在终端中运行时提示输入两次新密码；否则从标准输入读一行。
func resetPassword() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	log := logging.New(os.Stderr, slog.LevelWarn, nil)
	ctx := context.Background()
	database, err := db.Open(ctx, cfg.DBPath(), log)
	if err != nil {
		return err
	}
	defer database.Close()

	password, err := readNewPassword()
	if err != nil {
		return err
	}
	username, err := auth.NewService(database, nil, log).ResetPassword(ctx, password)
	if err != nil {
		var weak *auth.WeakPasswordError
		if errors.As(err, &weak) {
			return fmt.Errorf("password rejected (%s): at least %d characters, not a common password, not the username",
				weak.Reason, auth.MinPasswordLen)
		}
		return err
	}
	fmt.Printf("password for %q has been reset; all of its sessions were signed out\n", username)
	return nil
}

func readNewPassword() (string, error) {
	fd := int(os.Stdin.Fd()) //nolint:gosec // 文件描述符不会溢出
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprint(os.Stderr, "New password: ")
	p1, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Repeat new password: ")
	p2, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(p1) != string(p2) {
		return "", errors.New("passwords do not match")
	}
	return string(p1), nil
}
