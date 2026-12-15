package config

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := parse(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPPort != 8810 || c.DataDir != "/data" || c.CacheDir != "/cache" || c.SourceRoot != "/sources" ||
		c.RestoreRoot != "/restore" || c.RunDir != "/run/easybackup" || c.LogLevel != slog.LevelInfo ||
		c.Restic != "restic" || c.Rclone != "rclone" || c.MasterKey != nil || c.MasterKeyFile != "" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestOverrides(t *testing.T) {
	c, err := parse(env(map[string]string{
		"EASYBACKUP_HTTP_PORT":       "9000",
		"EASYBACKUP_DATA_DIR":        "/tmp/d",
		"EASYBACKUP_CACHE_DIR":       "/tmp/c",
		"EASYBACKUP_SOURCE_ROOT":     "/tmp/s",
		"EASYBACKUP_RESTORE_ROOT":    "/tmp/r",
		"EASYBACKUP_RUN_DIR":         "/tmp/run",
		"EASYBACKUP_MASTER_KEY_FILE": "/run/secrets/key",
		"EASYBACKUP_RESTIC":          "/opt/restic",
		"EASYBACKUP_RCLONE":          "/opt/rclone",
		"EASYBACKUP_LOG_LEVEL":       "debug",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPPort != 9000 || c.DataDir != "/tmp/d" || c.CacheDir != "/tmp/c" || c.SourceRoot != "/tmp/s" ||
		c.RestoreRoot != "/tmp/r" || c.RunDir != "/tmp/run" || c.MasterKeyFile != "/run/secrets/key" ||
		c.Restic != "/opt/restic" || c.Rclone != "/opt/rclone" || c.LogLevel != slog.LevelDebug {
		t.Fatalf("overrides not applied: %+v", c)
	}
}

func TestMasterKey(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	c, err := parse(env(map[string]string{"EASYBACKUP_MASTER_KEY": " " + base64.StdEncoding.EncodeToString(key) + "\n"}))
	if err != nil || !bytes.Equal(c.MasterKey, key) {
		t.Fatalf("key %x, err %v", c.MasterKey, err)
	}
	short := base64.StdEncoding.EncodeToString([]byte("s3cret-short"))
	for _, bad := range []string{"not base64!!", short} {
		_, err := parse(env(map[string]string{"EASYBACKUP_MASTER_KEY": bad}))
		if err == nil {
			t.Fatalf("%q accepted", bad)
		}
		// 错误信息里不能带密钥本身
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error leaks the key: %v", err)
		}
	}
}

func TestTrustedProxies(t *testing.T) {
	c, err := parse(env(map[string]string{
		"EASYBACKUP_TRUSTED_PROXIES": "172.17.0.1, 10.0.0.0/8 ,::1,,::ffff:192.168.1.9",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"172.17.0.1/32", "10.0.0.0/8", "::1/128", "192.168.1.9/32"}
	if len(c.TrustedProxies) != len(want) {
		t.Fatalf("proxies %v, want %v", c.TrustedProxies, want)
	}
	for i, p := range c.TrustedProxies {
		if p.String() != want[i] {
			t.Errorf("proxy %d = %s, want %s", i, p, want[i])
		}
	}
	if !c.TrustedProxies[1].Contains(netip.MustParseAddr("10.1.2.3")) {
		t.Error("10.0.0.0/8 should contain 10.1.2.3")
	}
}

func TestInvalid(t *testing.T) {
	for _, m := range []map[string]string{
		{"EASYBACKUP_HTTP_PORT": "0"},
		{"EASYBACKUP_HTTP_PORT": "70000"},
		{"EASYBACKUP_HTTP_PORT": "abc"},
		{"EASYBACKUP_LOG_LEVEL": "loud"},
		{"EASYBACKUP_TRUSTED_PROXIES": "proxy.local"},
		{"EASYBACKUP_TRUSTED_PROXIES": "10.0.0.0/33"},
	} {
		if _, err := parse(env(m)); err == nil {
			t.Errorf("expected error for %v", m)
		}
	}
}
