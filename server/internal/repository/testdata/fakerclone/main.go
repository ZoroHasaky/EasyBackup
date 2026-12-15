// 替身 rclone（M5 验收，docs/05 §8）：模拟 rclone 刷新了 OAuth 令牌。
// 把 RCLONE_CONFIG 里 token 一项改成新值，记下自己启动的时刻，再把参数原样交给真正的 rclone。
// restic 启动 rclone 时只传一个精简的环境，所以设置放在替身旁边的 fakerclone.conf 里：
// 第一行是真正的 rclone 的路径，第二行是日志文件。新令牌是 {"access_token":"refreshed-<纳秒>"}。
// 每次启动在日志文件里追加一行“开始 结束”的纳秒时间戳，测试用它判断两个操作是否重叠。
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var tokenLine = regexp.MustCompile(`(?m)^token = .*$`)

func main() {
	start := time.Now().UnixNano()
	self, _ := os.Executable()
	b, err := os.ReadFile(filepath.Join(filepath.Dir(self), "fakerclone.conf"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake rclone:", err)
		os.Exit(1)
	}
	conf := strings.Split(strings.TrimSpace(string(b)), "\n")
	real, logFile := conf[0], ""
	if len(conf) > 1 {
		logFile = conf[1]
	}
	if p := os.Getenv("RCLONE_CONFIG"); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			b = tokenLine.ReplaceAll(b, []byte(fmt.Sprintf(`token = {"access_token":"refreshed-%d"}`, start)))
			_ = os.WriteFile(p, b, 0o600)
		}
	}
	cmd := exec.Command(real, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	if logFile != "" {
		if fh, e := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); e == nil {
			fmt.Fprintf(fh, "%d %d %s\n", start, time.Now().UnixNano(), filepath.Dir(os.Getenv("RCLONE_CONFIG")))
			fh.Close()
		}
	}
	if ee, ok := err.(*exec.ExitError); ok {
		os.Exit(ee.ExitCode())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake rclone:", err)
		os.Exit(1)
	}
}
