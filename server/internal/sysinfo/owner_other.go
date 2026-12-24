//go:build !(linux || darwin || freebsd)

package sysinfo

import "os"

// CopyOwner 在没有属主概念的平台上什么也不做。
func CopyOwner(string, os.FileInfo) error { return nil }
