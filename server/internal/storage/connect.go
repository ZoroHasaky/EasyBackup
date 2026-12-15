package storage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"easybackup/internal/rclone"
	"easybackup/internal/restic"
)

// Engines 是 restic、rclone 的可执行文件和运行时目录。
type Engines struct {
	Restic string
	Rclone string
	// RunDir 存放临时的 rclone 配置（tmpfs），CacheDir 是 restic 的缓存
	RunDir   string
	CacheDir string
}

// Session 是一次操作的连接：restic 的环境和选项，以及要在结束时清理的临时配置。用完必须 Close。
type Session struct {
	Repo    *restic.Repo
	URL     string
	storage *Storage
	conf    *rclone.Config
	home    string
}

// RepoURL 返回仓库地址（docs/03 §2.2）。
//   - s3：s3:https://<Endpoint>/<Bucket>/<基础路径>/<仓库路径>
//   - 其余：rclone:eb:<基础路径>/<仓库路径>
func RepoURL(s *Storage, repoPath string) string {
	p := joinPath(s.BasePath, repoPath)
	if s.Type == TypeS3 {
		u := "s3:" + s.Config.Endpoint + "/" + s.Config.Bucket
		if p != "" {
			u += "/" + p
		}
		return u
	}
	return "rclone:" + rclone.Remote + ":" + p
}

func joinPath(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "/" + b
}

// section 生成 rclone 的配置段。webdav、openlist 的密码要转成 obscure 格式（docs/03 §2.3）。
func (s *Storage) section(ctx context.Context, ob rclone.Obscurer) (*rclone.Section, error) {
	switch s.Type {
	case TypeRclone:
		sec, _, err := rclone.ParseSection(s.Secret.Rclone)
		return sec, err
	case TypeWebDAV, TypeOpenList:
		sec := &rclone.Section{}
		sec.Set("type", "webdav")
		sec.Set("url", s.Config.URL)
		sec.Set("vendor", s.Config.Vendor)
		if s.Config.User != "" {
			sec.Set("user", s.Config.User)
		}
		if s.Secret.Password != "" {
			obscured, err := ob.Obscure(ctx, s.Secret.Password)
			if err != nil {
				return nil, err
			}
			sec.Set("pass", obscured)
		}
		return sec, nil
	}
	return nil, fmt.Errorf("storage type %s does not use rclone", s.Type)
}

// RepoOptions 是仓库层面的选项（docs/03 §3.2），零值表示用默认值。
type RepoOptions struct {
	LimitUploadKiB   int `json:"limitUploadKiB,omitempty"`
	LimitDownloadKiB int `json:"limitDownloadKiB,omitempty"`
	Connections      int `json:"connections,omitempty"`
	PackSizeMiB      int `json:"packSizeMiB,omitempty"`
}

// DefaultRepoOptions 是新建仓库时的默认值：openlist 类型连接少一些、包大一些，少触发网盘的限流（docs/03 §3.2）。
func DefaultRepoOptions(storageType string) RepoOptions {
	if storageType == TypeOpenList {
		return RepoOptions{Connections: 2, PackSizeMiB: 64}
	}
	return RepoOptions{}
}

// Connect 准备一次操作：渲染 rclone 配置（如果需要）、构造 restic 的环境和选项。
// repoPath 是存储的基础路径下的仓库路径，password 是仓库密码。
func Connect(ctx context.Context, e Engines, runner *restic.Runner, s *Storage, repoPath, password string, opts RepoOptions) (*Session, error) {
	home, err := mkHome(e.RunDir)
	if err != nil {
		return nil, err
	}
	// restic 在 TMPDIR 里组装数据包，目录不存在时 backup 在保存时失败
	if err := os.MkdirAll(filepath.Join(e.CacheDir, "tmp"), 0o700); err != nil {
		removeAll(home)
		return nil, err
	}
	sess := &Session{URL: RepoURL(s, repoPath), storage: s, home: home}
	env := restic.Env{
		Repository: sess.URL,
		Password:   password,
		CacheDir:   e.CacheDir + "/restic",
		TmpDir:     e.CacheDir + "/tmp",
		Home:       home,
		Extra:      map[string]string{},
	}
	ro := restic.Options{
		LimitUploadKiB:   opts.LimitUploadKiB,
		LimitDownloadKiB: opts.LimitDownloadKiB,
		PackSizeMiB:      opts.PackSizeMiB,
		Connections:      opts.Connections,
	}
	if s.Proxy != "" {
		// 存储设置了代理时用存储的设置（docs/03 §1.1）
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			env.Extra[k] = s.Proxy
		}
	} else {
		inheritProxy(env.Extra)
	}
	if s.Type == TypeS3 {
		env.Extra["AWS_ACCESS_KEY_ID"] = s.Config.AccessKey
		env.Extra["AWS_SECRET_ACCESS_KEY"] = s.Secret.SecretKey
		ro.Backend = "s3"
		ro.S3Region = s.Config.Region
		ro.S3BucketLookup = s.Config.BucketLookup
		if ro.S3Region == "" {
			// restic 在没有 region 时会先发一个请求去探测，很多兼容服务不支持
			ro.S3Region = "us-east-1"
		}
	} else {
		sec, err := s.section(ctx, rclone.Obscurer{Path: e.Rclone})
		if err != nil {
			removeAll(home)
			return nil, err
		}
		conf, err := rclone.Write(e.RunDir, sec)
		if err != nil {
			removeAll(home)
			return nil, err
		}
		sess.conf = conf
		env.Extra["RCLONE_CONFIG"] = conf.Path()
		if s.TPSLimit > 0 {
			env.Extra["RCLONE_TPSLIMIT"] = strconv.FormatFloat(s.TPSLimit, 'f', -1, 64)
		}
		ro.Backend = "rclone"
		ro.RcloneProgram = e.Rclone
		if runtime.GOOS == "windows" {
			// restic 按冒号拆 rclone.program，带盘符的路径会被拆坏。开发机上把 rclone 所在的目录放进 PATH，
			// 只传文件名（容器里是 /usr/local/bin/rclone，不受影响）
			ro.RcloneProgram = filepath.Base(e.Rclone)
			env.Extra["PATH"] = filepath.Dir(e.Rclone) + string(os.PathListSeparator) + os.Getenv("PATH")
		}
	}
	sess.Repo = &restic.Repo{Runner: runner, Env: env, Opts: ro}
	return sess, nil
}

// RefreshedToken 返回 rclone 在这次操作中刷新过的 OAuth 令牌，没有刷新时返回空串。
func (s *Session) RefreshedToken() (string, error) {
	if s.conf == nil {
		return "", nil
	}
	return s.conf.RefreshedToken()
}

// Close 删除临时配置和临时的 HOME 目录。
func (s *Session) Close() error {
	var err error
	if s.conf != nil {
		err = s.conf.Close()
	}
	removeAll(s.home)
	return err
}

// WithToken 返回把 token 换成新值后的 rclone 配置段文本，用于写回数据库。
func WithToken(rcloneText, token string) (string, error) {
	sec, name, err := rclone.ParseSection(rcloneText)
	if err != nil {
		return "", err
	}
	sec.Set("token", token)
	var b strings.Builder
	if name == "" {
		name = rclone.Remote
	}
	fmt.Fprintf(&b, "[%s]\n", name)
	for _, k := range sec.Keys {
		fmt.Fprintf(&b, "%s = %s\n", k, sec.Values[k])
	}
	return b.String(), nil
}

// RcloneConf 返回这个存储的 rclone 配置段文本（[eb] 一段），写进恢复凭据，用户可以直接保存成 rclone.conf（docs/03 §3.4）。
func (s *Storage) RcloneConf(ctx context.Context, rclonePath string) (string, error) {
	sec, err := s.section(ctx, rclone.Obscurer{Path: rclonePath})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[%s]\n", rclone.Remote)
	for _, k := range sec.Keys {
		fmt.Fprintf(&b, "%s = %s\n", k, sec.Values[k])
	}
	return b.String(), nil
}
