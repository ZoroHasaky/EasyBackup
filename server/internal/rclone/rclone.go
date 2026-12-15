// Package rclone 生成 restic 用的 rclone 临时配置，并在操作结束后取回刷新过的 OAuth 令牌（docs/03 §2.3）。
//
// rclone 的配置不以明文长期落盘：每次操作前在 RunDir（tmpfs）下建一个只有属主能访问的目录，
// 写一个只含 [eb] 一段的 rclone.conf，用完即删。
package rclone

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Remote 是临时配置里固定的远端名称。仓库地址写成 rclone:eb:<路径>（docs/03 §2.2）。
const Remote = "eb"

// 包装其他远端的类型：它们引用的远端不在粘贴的这一段里，不接受（docs/03 §2.3）。
var wrapperTypes = []string{"crypt", "alias", "union", "chunker", "compress", "combine", "hasher", "cache"}

// Section 是 rclone 配置里的一段：键值对，保持原来的顺序。
type Section struct {
	Keys   []string
	Values map[string]string
}

func (s *Section) Get(k string) string { return s.Values[k] }

func (s *Section) Set(k, v string) {
	if s.Values == nil {
		s.Values = map[string]string{}
	}
	if _, ok := s.Values[k]; !ok {
		s.Keys = append(s.Keys, k)
	}
	s.Values[k] = v
}

// Type 是这一段的 rclone 后端类型（type = ...）。
func (s *Section) Type() string { return s.Values["type"] }

// render 写成 [eb] 一段的配置文本。
func (s *Section) render() []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "[%s]\n", Remote)
	for _, k := range s.Keys {
		fmt.Fprintf(&b, "%s = %s\n", k, s.Values[k])
	}
	return b.Bytes()
}

// 解析粘贴的配置段时的错误，界面上按 Reason 显示原因。
var (
	ErrEmpty       = errors.New("rclone config: no section found")
	ErrMultiple    = errors.New("rclone config: more than one section")
	ErrNoType      = errors.New("rclone config: the section has no type")
	ErrWrapperType = errors.New("rclone config: wrapper remotes (crypt, alias, union, ...) reference other remotes and are not supported")
)

// ParseSection 解析粘贴的一段 rclone 配置（rclone config show <名称> 的输出）。
// 只接受一段；段名不要求，保存时一律换成 eb。返回原来的段名，界面上显示用。
func ParseSection(text string) (*Section, string, error) {
	var sec *Section
	var name string
	sections := 0
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sections++
			if sections > 1 {
				return nil, "", ErrMultiple
			}
			name = strings.TrimSpace(line[1 : len(line)-1])
			sec = &Section{}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, "", fmt.Errorf("rclone config: line %q is not key = value", line)
		}
		if sec == nil {
			// 没有段名的键值对：当作一段处理（用户只复制了下面的几行）
			sections = 1
			sec = &Section{}
		}
		sec.Set(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	if err := sc.Err(); err != nil {
		return nil, "", err
	}
	if sec == nil || len(sec.Keys) == 0 {
		return nil, "", ErrEmpty
	}
	if sec.Type() == "" {
		return nil, "", ErrNoType
	}
	if slices.Contains(wrapperTypes, sec.Type()) {
		return nil, "", ErrWrapperType
	}
	return sec, name, nil
}

// Obscurer 把明文密码转成 rclone 的 obscure 格式。
type Obscurer struct {
	// Path 是 rclone 可执行文件
	Path string
}

// Obscure 调用 rclone obscure -，明文从标准输入送入，不经过命令行参数（docs/03 §2.3）。
func (o Obscurer) Obscure(ctx context.Context, plain string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, o.Path, "obscure", "-") // #nosec G204 -- 固定的 rclone 可执行文件，参数数组
	// 不继承主进程的环境
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SYSTEMROOT=" + os.Getenv("SYSTEMROOT")}
	cmd.Stdin = strings.NewReader(plain)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("rclone obscure: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// Config 是渲染到临时目录里的配置文件。用完必须 Close。
type Config struct {
	dir  string
	path string
	// token 是渲染时的 OAuth 令牌，Close 前用 RefreshedToken 比较
	token string
}

// Path 是配置文件的路径，通过 RCLONE_CONFIG 交给 restic。
func (c *Config) Path() string { return c.path }

// Write 在 runDir 下建一个 0700 的临时目录，写入 0600 的 rclone.conf。
func Write(runDir string, sec *Section) (*Config, error) {
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return nil, fmt.Errorf("create run dir: %w", err)
	}
	dir, err := os.MkdirTemp(runDir, "rclone-")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- 目录需要执行位
		os.RemoveAll(dir)
		return nil, err
	}
	path := filepath.Join(dir, "rclone.conf")
	if err := os.WriteFile(path, sec.render(), 0o600); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &Config{dir: dir, path: path, token: sec.Get("token")}, nil
}

// RefreshedToken 重新读配置文件。token 一项与渲染时不同，说明 rclone 刷新过 OAuth 令牌，返回新值，
// 由调用方加密写回数据库（docs/03 §2.3）。没有变化时返回空串。
func (c *Config) RefreshedToken() (string, error) {
	b, err := os.ReadFile(c.path)
	if err != nil {
		return "", err
	}
	sec, _, err := ParseSection(string(b))
	if err != nil {
		return "", err
	}
	if t := sec.Get("token"); t != "" && t != c.token {
		return t, nil
	}
	return "", nil
}

// Close 删除临时目录。
func (c *Config) Close() error { return os.RemoveAll(c.dir) }

// HasToken 表示这一段带 OAuth 令牌：这类存储同一时间只运行一个操作（docs/03 §5.2）。
func (s *Section) HasToken() bool { return s.Get("token") != "" }
