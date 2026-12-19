// Package restic 调用 restic 子进程：构造命令和环境、逐行解析 JSON 输出、映射退出码、取消（docs/03 §1）。
//
// 每个操作启动一个 restic 进程，参数走命令行数组（不经过 shell），密码和凭据走环境变量。
// 环境变量从空白开始构造，不继承主进程的环境：主进程的环境里可能有 EASYBACKUP_MASTER_KEY。
package restic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// 退出码（docs/03 §1.3，restic 文档“Exit codes”）
const (
	ExitOK          = 0
	ExitFailure     = 1
	ExitGoRuntime   = 2
	ExitPartial     = 3 // backup：部分源文件读不了，快照照常生成
	ExitNoRepo      = 10
	ExitLockFailed  = 11
	ExitWrongPass   = 12
	ExitInterrupted = 130
)

// cancelGrace 是发出中断信号后等 restic 自己退出的时间，超过后强制结束（docs/03 §1.4）。
const cancelGrace = 30 * time.Second

// Env 是一次操作的环境：仓库地址、密码、存储凭据等。
type Env struct {
	Repository string
	Password   string
	// CacheDir 是 restic 的缓存目录，TmpDir 是组装数据包的临时目录（不要用内存盘 /tmp）
	CacheDir string
	TmpDir   string
	// Home 指向一个空目录，避免读到别处的配置
	Home string
	// Extra 是存储相关的变量：AWS_ACCESS_KEY_ID、RCLONE_CONFIG、代理等
	Extra map[string]string
}

// environ 生成子进程的全部环境变量。只有 PATH 和 TZ 取自主进程，其余都是显式给出的。
// Environ 返回启动 restic 时用的环境变量（测试里直接启动 restic 时用）。
func (e Env) Environ() []string { return e.environ() }

func (e Env) environ() []string {
	out := []string{
		"RESTIC_REPOSITORY=" + e.Repository,
		"RESTIC_PASSWORD=" + e.Password,
		// 进度每秒输出一次
		"RESTIC_PROGRESS_FPS=1",
	}
	add := func(k, v string) {
		if v != "" {
			out = append(out, k+"="+v)
		}
	}
	add("RESTIC_CACHE_DIR", e.CacheDir)
	add("TMPDIR", e.TmpDir)
	add("HOME", e.Home)
	// Extra 里有 PATH 时用 Extra 的（开发机上把 rclone 的目录加进去），否则取主进程的
	if _, ok := e.Extra["PATH"]; !ok {
		add("PATH", os.Getenv("PATH"))
	}
	add("TZ", os.Getenv("TZ"))
	if runtime.GOOS == "windows" {
		// Windows 上的 Go 程序没有这两个变量时找不到临时目录和系统目录，只在开发机上用
		add("SYSTEMROOT", os.Getenv("SYSTEMROOT"))
		add("TEMP", e.TmpDir)
		add("TMP", e.TmpDir)
		add("USERPROFILE", e.Home)
	}
	for k, v := range e.Extra {
		add(k, v)
	}
	return out
}

// Error 是 restic 以非零退出码结束。Message 是 exit_error 的内容，没有时是标准错误的最后几行。
type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("restic exited with code %d", e.Code)
	}
	return fmt.Sprintf("restic exited with code %d: %s", e.Code, e.Message)
}

// ExitCode 返回 err 里 restic 的退出码；不是 *Error 时返回 -1。
func ExitCode(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return -1
}

// ErrCanceled 表示操作因 ctx 取消而结束（用户取消或容器停止）。
var ErrCanceled = errors.New("restic: canceled")

// Runner 启动 restic 进程。
type Runner struct {
	// Path 是 restic 可执行文件
	Path string
	// Stderr 接收标准错误里不是 JSON 的行和单个文件的错误，写进运行日志。可以为空
	Stderr func(line string)
}

// Handler 处理标准输出的每一行。返回错误时停止解析（进程仍运行到结束）。
type Handler func(line []byte) error

// Run 执行一条 restic 命令。args 不含 --json，由这里加上。
// 标准输出逐行交给 onStdout（为空时丢弃）；标准错误里的 JSON 消息（error、exit_error）在这里解析。
// 返回 nil 表示退出码为 0；退出码为 3 时返回 *Error{Code: 3}，由调用方决定算不算成功。
func (r *Runner) Run(ctx context.Context, env Env, args []string, onStdout Handler) error {
	return r.run(ctx, env, args, func(stdout io.Reader) error {
		var handlerErr error
		sc := newScanner(stdout)
		for sc.Scan() {
			if onStdout == nil || handlerErr != nil {
				continue
			}
			if err := onStdout(sc.Bytes()); err != nil {
				handlerErr = err
			}
		}
		return handlerErr
	}, false)
}

// Stream 执行一条输出原始数据的命令（dump），标准输出原样写到 w。
// 写 w 出错（下载的客户端断开）时结束 restic，返回写入的错误。
func (r *Runner) Stream(ctx context.Context, env Env, args []string, w io.Writer) error {
	return r.run(ctx, env, args, func(stdout io.Reader) error {
		_, err := io.Copy(w, stdout)
		return err
	}, true)
}

// run 启动 restic，consume 读完标准输出。stopOnErr 为 true 时 consume 出错就结束进程，并返回这个错误。
func (r *Runner) run(ctx context.Context, env Env, args []string, consume func(io.Reader) error, stopOnErr bool) error {
	cmd := exec.Command(r.Path, append([]string{"--json"}, args...)...) // #nosec G204 -- 固定的 restic 可执行文件，参数数组，不经过 shell
	cmd.Env = env.environ()
	cmd.Dir = env.Home
	setParentDeathSignal(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start restic: %w", err)
	}
	bindToParent(cmd)

	// ctx 取消时先发中断信号，restic 会停止上传并释放仓库锁；超过 cancelGrace 再强制结束
	done := make(chan struct{})
	var canceled bool
	var mu sync.Mutex
	go func() {
		select {
		case <-ctx.Done():
			mu.Lock()
			canceled = true
			mu.Unlock()
			_ = interrupt(cmd.Process)
			select {
			case <-done:
			case <-time.After(cancelGrace):
				_ = cmd.Process.Kill()
			}
		case <-done:
		}
	}()

	var wg sync.WaitGroup
	var handlerErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		handlerErr = consume(stdout)
		if handlerErr != nil && stopOnErr {
			_ = cmd.Process.Kill()
		}
		// 读完剩下的输出，restic 不会因为管道写满而卡住
		_, _ = io.Copy(io.Discard, stdout)
	}()
	var ee exitError
	var tail tailLines
	go func() {
		defer wg.Done()
		sc := newScanner(stderr)
		for sc.Scan() {
			line := sc.Text()
			if ee.parse(line) {
				continue
			}
			tail.add(line)
			if r.Stderr != nil {
				r.Stderr(line)
			}
		}
	}()
	wg.Wait()
	waitErr := cmd.Wait()
	close(done)

	mu.Lock()
	wasCanceled := canceled
	mu.Unlock()
	if wasCanceled {
		return ErrCanceled
	}
	if stopOnErr && handlerErr != nil {
		return handlerErr
	}
	if waitErr != nil {
		var xe *exec.ExitError
		if !errors.As(waitErr, &xe) {
			return fmt.Errorf("restic: %w", waitErr)
		}
		code := xe.ExitCode()
		msg := ee.message
		if msg == "" {
			msg = tail.String()
		}
		// rclone 类存储连不上、密码错时，exit_error 只说 rclone 退出了；具体原因（401、connection refused）
		// 在 rclone 写到标准错误的上一行（docs/03 §2.4）
		if tail.rclone != "" && !strings.Contains(msg, tail.rclone) {
			msg += "\n" + tail.rclone
		}
		return &Error{Code: code, Message: msg}
	}
	return handlerErr
}

func newScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	// status 消息里的 current_files 可能是很长的路径
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	return sc
}

// exitError 从标准错误里取 exit_error 的 message。
type exitError struct{ message string }

// parse 处理一行标准错误。是 exit_error 时返回 true（不再写进日志，原因作为错误返回）。
// error 消息（单个文件读不了）转换成一行可读的文字，交给日志。
func (e *exitError) parse(line string) bool {
	if !strings.HasPrefix(line, "{") {
		return false
	}
	var m struct {
		MessageType string `json:"message_type"`
		Code        int    `json:"code"`
		Message     string `json:"message"`
	}
	if json.Unmarshal([]byte(line), &m) != nil {
		return false
	}
	if m.MessageType == "exit_error" {
		e.message = m.Message
		return true
	}
	return false
}

// tailLines 保留最后几行标准错误，restic 没有输出 exit_error 时用作失败原因；
// 另外记下 rclone 输出的最后一行（以 "rclone: " 开头）。
type tailLines struct {
	lines  []string
	rclone string
}

const tailKeep = 5

func (t *tailLines) add(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	if rest, ok := strings.CutPrefix(line, "rclone: "); ok {
		t.rclone = "rclone: " + stripRcloneTime(rest)
	}
	t.lines = append(t.lines, line)
	if len(t.lines) > tailKeep {
		t.lines = t.lines[1:]
	}
}

// stripRcloneTime 去掉 rclone 日志行开头的时间（2026/12/15 09:43:43），同一原因每次的文字相同。
func stripRcloneTime(s string) string {
	if len(s) > 20 && s[4] == '/' && s[7] == '/' && s[10] == ' ' && s[13] == ':' {
		return strings.TrimSpace(s[20:])
	}
	return s
}

func (t *tailLines) String() string { return strings.Join(t.lines, "\n") }

// interrupt 请求 restic 停止。Windows 上不能发 SIGINT，直接结束进程（docs/03 §1.4，只用于开发机）。
func interrupt(p *os.Process) error {
	if runtime.GOOS == "windows" {
		return p.Kill()
	}
	return p.Signal(os.Interrupt)
}

// decodeJSON 把整个标准输出当作一个 JSON 文档解析（snapshots、stats、forget）。
func decodeJSON(buf *bytes.Buffer, v any) error {
	if err := json.Unmarshal(buf.Bytes(), v); err != nil {
		return fmt.Errorf("parse restic output: %w", err)
	}
	return nil
}
