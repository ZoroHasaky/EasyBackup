// Package storage 管理存储（docs/03 §2）：四种类型的配置和校验、凭据加密保存、
// 把一个存储变成 restic 的仓库地址和环境（S3 走原生后端，其余走 rclone 后端），以及测试连接。
package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	"easybackup/internal/apierr"
	"easybackup/internal/rclone"
)

// 存储类型
const (
	TypeS3       = "s3"
	TypeWebDAV   = "webdav"
	TypeOpenList = "openlist"
	TypeRclone   = "rclone"
)

// S3 的服务商预设：决定默认的寻址方式（docs/03 §2.1）。
var s3Presets = map[string]string{
	"aws":     "auto",
	"aliyun":  "dns",
	"tencent": "dns",
	"r2":      "path",
	"b2":      "auto",
	"minio":   "path",
	"custom":  "auto",
}

// WebDAV 的厂商类型（rclone 的 webdav vendor）
var webdavVendors = []string{"other", "nextcloud", "owncloud", "sharepoint", "sharepoint-ntlm", "fastmail", "infinitescale", "rclone"}

// Config 是不敏感的字段，明文保存在 config_json 里，接口里原样返回。
type Config struct {
	// S3
	Preset       string `json:"preset,omitempty"`
	Endpoint     string `json:"endpoint,omitempty"`
	Region       string `json:"region,omitempty"`
	Bucket       string `json:"bucket,omitempty"`
	AccessKey    string `json:"accessKey,omitempty"`
	BucketLookup string `json:"bucketLookup,omitempty"`
	// WebDAV、OpenList
	URL    string `json:"url,omitempty"`
	Vendor string `json:"vendor,omitempty"`
	User   string `json:"user,omitempty"`
	// rclone：粘贴的配置段的类型和原来的段名，只用于显示
	RcloneType string `json:"rcloneType,omitempty"`
	RcloneName string `json:"rcloneName,omitempty"`
}

// Secret 是敏感的字段，整体 JSON 后加密保存在 secret_enc 里，接口里只返回“已设置”。
type Secret struct {
	SecretKey string `json:"secretKey,omitempty"`
	Password  string `json:"password,omitempty"`
	// Rclone 是粘贴的整段 rclone 配置（docs/03 §2.3：整段按敏感数据保存）
	Rclone string `json:"rclone,omitempty"`
}

// Storage 是一个存储的全部内容（凭据已解密）。
type Storage struct {
	ID       string
	Name     string
	Type     string
	Config   Config
	Secret   Secret
	BasePath string
	Proxy    string
	TPSLimit float64
	// CreatedAt、UpdatedAt 是 UTC 毫秒时间戳
	CreatedAt int64
	UpdatedAt int64
}

// 业务错误码
var (
	ErrNameTaken = apierr.New(http.StatusConflict, "storage_name_taken", "a storage with this name already exists")
	ErrInUse     = apierr.New(http.StatusConflict, "storage_in_use", "storage is used by repositories")
	ErrNotFound  = apierr.NotFound("storage not found")
)

func invalid(field, msg string) error {
	return apierr.BadRequest(msg).WithDetails(map[string]any{"field": field})
}

// normalize 校验并整理一个存储的字段。新建和修改共用；修改时没有填的敏感字段已经用原值补上。
func (s *Storage) normalize() error {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" || utf8.RuneCountInString(s.Name) > 64 {
		return invalid("name", "name must be 1-64 characters")
	}
	bp, err := cleanPath(s.BasePath)
	if err != nil {
		return invalid("basePath", err.Error())
	}
	s.BasePath = bp
	if s.Proxy = strings.TrimSpace(s.Proxy); s.Proxy != "" {
		u, err := url.Parse(s.Proxy)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") || u.Host == "" {
			return invalid("proxy", "proxy must be http://, https:// or socks5:// with a host")
		}
	}
	if s.TPSLimit < 0 || s.TPSLimit > 1000 {
		return invalid("tpsLimit", "tpsLimit must be between 0 and 1000")
	}
	c := &s.Config
	switch s.Type {
	case TypeS3:
		if c.Preset == "" {
			c.Preset = "custom"
		}
		lookup, ok := s3Presets[c.Preset]
		if !ok {
			return invalid("preset", "unknown preset")
		}
		if c.BucketLookup == "" {
			c.BucketLookup = lookup
		}
		if c.BucketLookup != "auto" && c.BucketLookup != "dns" && c.BucketLookup != "path" {
			return invalid("bucketLookup", "bucketLookup must be auto, dns or path")
		}
		ep, err := cleanEndpoint(c.Endpoint)
		if err != nil {
			return invalid("endpoint", err.Error())
		}
		c.Endpoint = ep
		c.Region = strings.TrimSpace(c.Region)
		c.Bucket = strings.TrimSpace(c.Bucket)
		if c.Bucket == "" || strings.ContainsAny(c.Bucket, "/ \\") {
			return invalid("bucket", "bucket is required and must not contain / or spaces")
		}
		c.AccessKey = strings.TrimSpace(c.AccessKey)
		if c.AccessKey == "" {
			return invalid("accessKey", "accessKey is required")
		}
		if s.Secret.SecretKey == "" {
			return invalid("secretKey", "secretKey is required")
		}
		c.URL, c.Vendor, c.User, c.RcloneType, c.RcloneName = "", "", "", "", ""
		s.Secret.Password, s.Secret.Rclone = "", ""
		s.TPSLimit = 0 // S3 走 restic 原生后端，没有 rclone 的请求速率上限
	case TypeWebDAV, TypeOpenList:
		if s.Type == TypeOpenList {
			if strings.TrimSpace(c.URL) == "" {
				c.URL = "http://openlist:5244/dav"
			}
			// OpenList 是 webdav 的预设，厂商类型固定为 other（docs/03 §2.1）
			c.Vendor = "other"
			// OpenList 的根目录是虚拟的，只列出各个挂载点，不能在下面建目录：仓库必须放在某个挂载点下面
			if s.BasePath == "" {
				return invalid("basePath", "base path is required for OpenList: the mount path in OpenList, for example quark/backup")
			}
		}
		u, err := url.Parse(strings.TrimSpace(c.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return invalid("url", "url must be http:// or https:// with a host, without user info")
		}
		c.URL = strings.TrimRight(u.String(), "/")
		if c.Vendor == "" {
			c.Vendor = "other"
		}
		if !contains(webdavVendors, c.Vendor) {
			return invalid("vendor", "unknown vendor")
		}
		c.User = strings.TrimSpace(c.User)
		c.Preset, c.Endpoint, c.Region, c.Bucket, c.AccessKey, c.BucketLookup, c.RcloneType, c.RcloneName = "", "", "", "", "", "", "", ""
		s.Secret.SecretKey, s.Secret.Rclone = "", ""
	case TypeRclone:
		sec, name, err := rclone.ParseSection(s.Secret.Rclone)
		if err != nil {
			return invalid("rclone", err.Error())
		}
		c.RcloneType, c.RcloneName = sec.Type(), name
		c.Preset, c.Endpoint, c.Region, c.Bucket, c.AccessKey, c.BucketLookup, c.URL, c.Vendor, c.User = "", "", "", "", "", "", "", "", ""
		s.Secret.SecretKey, s.Secret.Password = "", ""
	default:
		return invalid("type", "type must be s3, webdav, openlist or rclone")
	}
	return nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// cleanEndpoint 接受 host、host:port 或带 http(s):// 的写法，统一成带协议、不带路径的形式。
func cleanEndpoint(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("endpoint is required")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", errors.New("endpoint must be a host name, optionally with http:// or https://")
	}
	if p := strings.Trim(u.Path, "/"); p != "" {
		return "", errors.New("endpoint must not contain a path; put the bucket in its own field")
	}
	return u.Scheme + "://" + u.Host, nil
}

// cleanPath 整理基础路径和仓库路径：去掉首尾的 /，不允许 . 和 .. 段、反斜杠和控制字符。空串表示根。
func cleanPath(p string) (string, error) {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" {
		return "", nil
	}
	if len(p) > 512 || strings.ContainsAny(p, "\\:") || strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", errors.New("path must not contain \\, : or control characters")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("path must not contain empty, . or .. segments")
		}
	}
	return path.Clean(p), nil
}

// CleanPath 整理仓库路径，规则同基础路径。
func CleanPath(p string) (string, error) { return cleanPath(p) }

// marshal 返回 config_json 和 secret 的 JSON。
func (s *Storage) marshal() (cfg, secret []byte, err error) {
	if cfg, err = json.Marshal(s.Config); err != nil {
		return nil, nil, err
	}
	if secret, err = json.Marshal(s.Secret); err != nil {
		return nil, nil, err
	}
	return cfg, secret, nil
}

// Summary 是列表里显示的概要：Endpoint 和 Bucket，或地址，或 rclone 的类型。
func (s *Storage) Summary() string {
	switch s.Type {
	case TypeS3:
		return strings.TrimPrefix(strings.TrimPrefix(s.Config.Endpoint, "https://"), "http://") + " / " + s.Config.Bucket
	case TypeRclone:
		return fmt.Sprintf("rclone · %s", s.Config.RcloneType)
	default:
		return s.Config.URL
	}
}

// HasOAuthToken 表示这个存储的配置里带 OAuth 令牌，同一时间只运行一个操作（docs/03 §5.2）。
func (s *Storage) HasOAuthToken() bool {
	if s.Type != TypeRclone {
		return false
	}
	sec, _, err := rclone.ParseSection(s.Secret.Rclone)
	return err == nil && sec.HasToken()
}
