package sysinfo

import "golang.org/x/sys/windows"

// Free 返回 path 所在卷的可用空间（字节），读不到时返回 -1。
func Free(path string) int64 {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return -1
	}
	var avail, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &free); err != nil {
		return -1
	}
	return int64(avail) //nolint:gosec // 卷的大小不会溢出 int64
}
