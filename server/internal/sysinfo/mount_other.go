//go:build !linux

package sysinfo

// readOnly 在 Linux 以外无法可靠判断，一律返回 false。目标平台是 Linux 容器（docs/02 §7）。
func readOnly(string) bool { return false }
