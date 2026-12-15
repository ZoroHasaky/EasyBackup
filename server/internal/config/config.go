// Package config 从环境变量读取启动配置（docs/03 §13）。其余设置保存在数据库中。
package config

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	HTTPPort int
	// DataDir 存放数据库、主密钥、运行日志、升级前的数据库备份
	DataDir string
	// CacheDir 是 restic 的缓存，删掉后会自动重建
	CacheDir    string
	SourceRoot  string
	RestoreRoot string
	// RunDir 存放运行时生成的 rclone 配置（含凭据），应在 tmpfs 上（docs/02 §6）
	RunDir string
	// MasterKey 来自 EASYBACKUP_MASTER_KEY（base64），MasterKeyFile 来自 EASYBACKUP_MASTER_KEY_FILE。
	// 都没有时用 DataDir/master.key（docs/03 §8.2）
	MasterKey     []byte
	MasterKeyFile string
	// TrustedProxies 中的地址发来的 X-Forwarded-For 才被采信（docs/03 §9）
	TrustedProxies []netip.Prefix
	LogLevel       slog.Level
	// Restic、Rclone 是可执行文件，默认在 PATH 中查找
	Restic string
	Rclone string
}

func FromEnv() (Config, error) {
	return parse(os.Getenv)
}

func parse(getenv func(string) string) (Config, error) {
	c := Config{
		HTTPPort:    8810,
		DataDir:     "/data",
		CacheDir:    "/cache",
		SourceRoot:  "/sources",
		RestoreRoot: "/restore",
		RunDir:      "/run/easybackup",
		LogLevel:    slog.LevelInfo,
		Restic:      "restic",
		Rclone:      "rclone",
	}
	for key, dst := range map[string]*string{
		"EASYBACKUP_DATA_DIR": &c.DataDir, "EASYBACKUP_CACHE_DIR": &c.CacheDir,
		"EASYBACKUP_SOURCE_ROOT": &c.SourceRoot, "EASYBACKUP_RESTORE_ROOT": &c.RestoreRoot,
		"EASYBACKUP_RUN_DIR": &c.RunDir, "EASYBACKUP_MASTER_KEY_FILE": &c.MasterKeyFile,
		"EASYBACKUP_RESTIC": &c.Restic, "EASYBACKUP_RCLONE": &c.Rclone,
	} {
		if v := getenv(key); v != "" {
			*dst = v
		}
	}
	if v := getenv("EASYBACKUP_HTTP_PORT"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return Config{}, fmt.Errorf("EASYBACKUP_HTTP_PORT: invalid port %q (allowed 1-65535)", v)
		}
		c.HTTPPort = p
	}
	if v := getenv("EASYBACKUP_LOG_LEVEL"); v != "" {
		if err := c.LogLevel.UnmarshalText([]byte(strings.ToUpper(v))); err != nil {
			return Config{}, fmt.Errorf("EASYBACKUP_LOG_LEVEL: %w", err)
		}
	}
	if v := strings.TrimSpace(getenv("EASYBACKUP_MASTER_KEY")); v != "" {
		key, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			// 不把值写进错误信息
			return Config{}, fmt.Errorf("EASYBACKUP_MASTER_KEY: not valid base64")
		}
		if len(key) != 32 {
			return Config{}, fmt.Errorf("EASYBACKUP_MASTER_KEY: want 32 bytes after base64 decoding, got %d "+
				"(generate one with: openssl rand -base64 32)", len(key))
		}
		c.MasterKey = key
	}
	if v := getenv("EASYBACKUP_TRUSTED_PROXIES"); v != "" {
		for _, s := range strings.Split(v, ",") {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			p, err := parsePrefix(s)
			if err != nil {
				return Config{}, fmt.Errorf("EASYBACKUP_TRUSTED_PROXIES: %w", err)
			}
			c.TrustedProxies = append(c.TrustedProxies, p)
		}
	}
	return c, nil
}

// parsePrefix 接受单个 IP（视为 /32 或 /128）或 CIDR 网段。
func parsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

func (c Config) HTTPAddr() string {
	return fmt.Sprintf(":%d", c.HTTPPort)
}

// DBPath 是 SQLite 数据库文件的位置。
func (c Config) DBPath() string {
	return filepath.Join(c.DataDir, "easybackup.db")
}
