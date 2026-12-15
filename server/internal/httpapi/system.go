package httpapi

import (
	"context"
	"time"

	"easybackup/internal/sysinfo"
	"easybackup/internal/version"
)

// dirSizeTimeout 是统计数据目录、缓存目录占用的时间上限。
const dirSizeTimeout = 3 * time.Second

func usage(ctx context.Context, dir string) DirUsage {
	size, complete := sysinfo.DirSize(ctx, dir)
	return DirUsage{Size: size, Complete: complete, Free: sysinfo.Free(dir)}
}

func (s *Server) GetSystemStatus(ctx context.Context, _ GetSystemStatusRequestObject) (GetSystemStatusResponseObject, error) {
	dirs, err := sysinfo.ListDirs(s.sourceRoot)
	if err != nil {
		s.log.Warn("list source dirs", "dir", s.sourceRoot, "err", err)
		dirs = []sysinfo.Dir{}
	}
	sources := make([]MountedDir, len(dirs))
	for i, d := range dirs {
		sources[i] = MountedDir{Name: d.Name, ReadOnly: d.ReadOnly}
	}
	sctx, cancel := context.WithTimeout(ctx, dirSizeTimeout)
	defer cancel()
	// 两个目录同时统计，共用一个时间上限
	cacheC := make(chan DirUsage, 1)
	go func() { cacheC <- usage(sctx, s.cacheDir) }()
	data := usage(sctx, s.dataDir)
	return GetSystemStatus200JSONResponse{
		Version: version.Version, ResticVersion: s.repos.ResticVersion, RcloneVersion: s.repos.RcloneVersion, Timezone: s.timezone,
		SourceRoot: s.sourceRoot, Sources: sources,
		RestoreRoot: s.restoreRoot, RestoreWritable: sysinfo.Writable(s.restoreRoot), RestoreFree: sysinfo.Free(s.restoreRoot),
		DataDir: s.dataDir, Data: data, CacheDir: s.cacheDir, Cache: <-cacheC,
		MasterKeySource: SystemStatusMasterKeySource(s.keySource),
	}, nil
}
