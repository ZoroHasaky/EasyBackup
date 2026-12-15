//go:build linux || darwin || freebsd

package sysinfo

import "golang.org/x/sys/unix"

// Free 返回 path 所在文件系统的可用空间（字节），读不到时返回 -1。
func Free(path string) int64 {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize) //nolint:gosec // 块数和块大小不会溢出 int64
}
