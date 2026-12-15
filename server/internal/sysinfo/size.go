package sysinfo

import (
	"context"
	"io/fs"
	"path/filepath"
)

// DirSize 统计目录下文件的总大小。ctx 结束时停止，complete 为 false，size 是已经统计到的部分
// （restic 的缓存可能有几十万个文件，系统页不能一直等）。读不了的子目录跳过。
func DirSize(ctx context.Context, dir string) (size int64, complete bool) {
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size, err == nil
}
