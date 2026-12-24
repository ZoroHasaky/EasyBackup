//go:build linux || darwin || freebsd

package sysinfo

import (
	"os"
	"syscall"
)

// CopyOwner 把 fi 的属主和属组设到 path 上（覆盖源文件时保持原来的属主）。没有权限时返回错误，调用方决定是否忽略。
func CopyOwner(path string, fi os.FileInfo) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return os.Lchown(path, int(st.Uid), int(st.Gid))
}
