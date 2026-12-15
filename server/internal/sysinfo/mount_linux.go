package sysinfo

import "golang.org/x/sys/unix"

// readOnly 判断目录所在的文件系统是否只读挂载（compose 里的 :ro）。
func readOnly(path string) bool {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return false
	}
	return st.Flags&unix.ST_RDONLY != 0
}
