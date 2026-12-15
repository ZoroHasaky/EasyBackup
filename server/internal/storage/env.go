package storage

import (
	"os"
)

// mkHome 在 runDir 下建一个空的 HOME 目录给子进程，避免读到别处的配置（docs/03 §1.1）。
func mkHome(runDir string) (string, error) {
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(runDir, "home-")
}

func removeAll(dir string) {
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// inheritProxy 沿用容器的代理设置（存储没有单独设置代理时，docs/03 §1.1）。
func inheritProxy(env map[string]string) {
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
}
