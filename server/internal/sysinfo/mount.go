// Package sysinfo 读取与平台有关的目录信息：是否只读挂载、是否可写。
package sysinfo

import (
	"os"
	"path/filepath"
	"slices"
)

// Dir 是根目录下的一个子目录。
type Dir struct {
	Name     string
	ReadOnly bool
}

// ListDirs 列出 root 下的子目录（不跟随符号链接），按名称排序。root 不存在时返回空列表。
func ListDirs(root string) ([]Dir, error) {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return []Dir{}, nil
	}
	if err != nil {
		return nil, err
	}
	dirs := []Dir{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirs = append(dirs, Dir{Name: e.Name(), ReadOnly: readOnly(filepath.Join(root, e.Name()))})
	}
	slices.SortFunc(dirs, func(a, b Dir) int {
		if a.Name < b.Name {
			return -1
		}
		if a.Name > b.Name {
			return 1
		}
		return 0
	})
	return dirs, nil
}

// ReadOnly 判断目录所在的文件系统是否只读挂载。Linux 以外一律返回 false。
func ReadOnly(path string) bool { return readOnly(path) }

// Writable 尝试在 dir 中创建再删除一个临时文件。
func Writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".easybackup-write-check-")
	if err != nil {
		return false
	}
	f.Close()
	return os.Remove(f.Name()) == nil
}
