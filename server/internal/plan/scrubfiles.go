package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"easybackup/internal/apierr"
	"easybackup/internal/engine"
	"easybackup/internal/repository"
	"easybackup/internal/sysinfo"
)

// 源文件检查报告的文件：预览、覆盖源文件（docs/05 §14.12）。

// replacedSuffix 是覆盖源文件前留下的原文件副本的后缀，放在恢复目录里同一个文件的旁边。
const replacedSuffix = ".replaced"

// ErrAlreadyReplaced 表示这个恢复出来的文件已经覆盖过源文件。
var ErrAlreadyReplaced = apierr.New(409, "already_replaced", "this restored file has already replaced the source file")

// ErrSourceChanged 表示源文件在检查之后被改过，不再覆盖，免得丢掉新的修改。
var ErrSourceChanged = apierr.New(409, "source_changed", "the source file was modified after the source check; it is not replaced")

// localPath 把快照里的路径变成本机路径。容器里两者相同；Windows 上快照里是 /C/...（本机开发和测试）。
func localPath(p string) string {
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == '/' {
		return p[1:2] + ":" + filepath.FromSlash(p[2:])
	}
	return filepath.FromSlash(p)
}

// reportedFile 返回最近一次检查报告的这个文件和这次检查。
func (s *Service) reportedFile(ctx context.Context, planID, file string) (*LastScrubRun, *SuspectFile, error) {
	if _, err := s.Get(ctx, planID); err != nil {
		return nil, nil, err
	}
	last, err := s.LastScrub(ctx, planID)
	if err != nil {
		return nil, nil, err
	}
	f, ok := last.reported()[file]
	if !ok {
		return nil, nil, errNotReported(file)
	}
	return last, f, nil
}

// SourceFile 返回最近一次检查报告的文件在源目录里的本机路径（预览现在的文件）。
func (s *Service) SourceFile(ctx context.Context, planID, file string) (string, error) {
	if _, _, err := s.reportedFile(ctx, planID, file); err != nil {
		return "", err
	}
	p := localPath(file)
	if !within(s.sourceRoot, p) {
		return "", errNotReported(file)
	}
	return p, nil
}

// DumpBaseline 把最近一次检查报告的文件在基准快照里的版本写到 w（预览好的版本）。
// start 在第一个字节写出前调用；开始写出后出错返回 *repository.DownloadInterrupted。
func (s *Service) DumpBaseline(ctx context.Context, planID, file string, start func(), w io.Writer) error {
	last, _, err := s.reportedFile(ctx, planID, file)
	if err != nil {
		return err
	}
	if last.Summary.BaselineID == "" {
		return apierr.Conflict("the latest source check has no baseline snapshot")
	}
	return s.repos.DumpFile(ctx, last.Record.RepositoryID, last.Summary.BaselineID, file, start, w)
}

// restoredRun 读出一次只恢复几个文件的恢复（RestoreSuspects 发起的）。
func (s *Service) restoredRun(ctx context.Context, runID string) (*engine.Record, *repository.RestoreSummary, error) {
	r, err := s.engine.Get(ctx, runID)
	if err != nil {
		return nil, nil, err
	}
	var sum repository.RestoreSummary
	if r.Kind != engine.KindRestore || json.Unmarshal(r.Summary, &sum) != nil || len(sum.Files) == 0 || sum.Mode != repository.RestoreNew {
		return nil, nil, apierr.BadRequest("this run did not restore selected files to a new directory")
	}
	return r, &sum, nil
}

// RestoredFile 返回一次只恢复几个文件的恢复里，这个文件恢复出来的本机路径。
func (s *Service) RestoredFile(ctx context.Context, runID, file string) (string, error) {
	_, sum, err := s.restoredRun(ctx, runID)
	if err != nil {
		return "", err
	}
	if !slices.Contains(sum.Files, file) {
		return "", apierr.BadRequest("not restored by this run: " + file).WithDetails(map[string]any{"field": "path"})
	}
	return restoredPath(sum.Target, file), nil
}

// restoredPath 是快照里的 file 恢复到 target 下的位置（restic 按快照里的绝对路径建目录）。
func restoredPath(target, file string) string {
	return filepath.Join(filepath.FromSlash(target), filepath.FromSlash(strings.TrimPrefix(file, "/")))
}

// within 判断 p 是否在 root 下面。
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

// ReplacedFile 是覆盖源文件的一个文件的结果。
type ReplacedFile struct {
	Path string `json:"path"`
	// Backup 是覆盖前原文件的副本（恢复目录里），原文件读不了时为空，BackupError 是原因
	Backup      string `json:"backup,omitempty"`
	BackupError string `json:"backupError,omitempty"`
	Error       string `json:"error,omitempty"`
}

// ReplaceSummary 是覆盖源文件的汇总，保存在运行记录的 summary 里。
type ReplaceSummary struct {
	Mode         string         `json:"mode"`
	RestoreRunID string         `json:"restoreRunId"`
	Target       string         `json:"target"`
	Files        []ReplacedFile `json:"files"`
}

// ModeReplace 是覆盖源文件的运行在汇总里的 mode（运行类型是 restore）。
const ModeReplace = "replace"

// ReplaceSources 用一次只恢复几个文件的恢复出来的文件覆盖源文件（docs/05 §14.12）。files 为空时是这次恢复的全部文件。
// 只覆盖最近一次检查报告、检查之后没有改过的文件；覆盖前把原文件复制一份放在恢复出来的文件旁边（<文件名>.replaced）。
// 作为一次运行放进队列，返回运行 ID。
func (s *Service) ReplaceSources(ctx context.Context, runID string, files []string) (string, error) {
	r, sum, err := s.restoredRun(ctx, runID)
	if err != nil {
		return "", err
	}
	if r.Status != engine.StatusSuccess {
		return "", apierr.Conflict("the restore did not succeed")
	}
	if r.PlanID == "" {
		return "", apierr.BadRequest("this restore does not belong to a plan")
	}
	if len(files) == 0 {
		files = sum.Files
	}
	last, err := s.LastScrub(ctx, r.PlanID)
	if err != nil {
		return "", err
	}
	reported := last.reported()
	for _, f := range files {
		if !slices.Contains(sum.Files, f) {
			return "", apierr.BadRequest("not restored by this run: " + f).WithDetails(map[string]any{"field": "files"})
		}
		if _, ok := reported[f]; !ok {
			return "", errNotReported(f)
		}
		dst := localPath(f)
		if !within(s.sourceRoot, dst) {
			return "", errNotReported(f)
		}
		if sysinfo.ReadOnly(filepath.Dir(dst)) || !sysinfo.Writable(filepath.Dir(dst)) {
			return "", repository.ErrSourcesReadOnly
		}
		if _, err := os.Lstat(restoredPath(sum.Target, f) + replacedSuffix); err == nil {
			return "", ErrAlreadyReplaced.WithDetails(map[string]any{"path": f})
		}
		if err := sourceUnchanged(dst, reported[f]); err != nil {
			return "", err
		}
	}
	id, err := s.engine.Enqueue(ctx, engine.Job{
		Kind: engine.KindRestore, Trigger: engine.TriggerManual, PlanID: r.PlanID, Unique: "replace:" + r.PlanID, Priority: true,
		Op: func(ctx context.Context, run *engine.Run) engine.Result {
			return s.replace(ctx, run, r.ID, sum.Target, files, reported)
		},
	})
	if errors.Is(err, engine.ErrDuplicate) {
		return "", apierr.Conflict("source files of this plan are already being replaced")
	}
	return id, err
}

// sourceUnchanged 检查源文件还是检查时的样子（大小和修改时间）。检查时没读出元数据、或文件已经不在了时不检查。
func sourceUnchanged(dst string, rep *SuspectFile) error {
	fi, err := os.Lstat(dst)
	if errors.Is(err, os.ErrNotExist) || rep == nil || rep.Mtime.IsZero() {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() != rep.Size || !fi.ModTime().Equal(rep.Mtime) {
		return ErrSourceChanged.WithDetails(map[string]any{"path": filepath.ToSlash(dst)})
	}
	return nil
}

func (s *Service) replace(ctx context.Context, run *engine.Run, restoreRunID, target string, files []string, reported map[string]*SuspectFile) engine.Result {
	sum := &ReplaceSummary{Mode: ModeReplace, RestoreRunID: restoreRunID, Target: target, Files: []ReplacedFile{}}
	run.Logf("replace %d source file(s) with the files restored by run %s to %s", len(files), restoreRunID, target)
	failed := 0
	for _, f := range files {
		if ctx.Err() != nil {
			return engine.Result{Summary: sum, Err: ctx.Err()}
		}
		res := ReplacedFile{Path: f}
		if err := s.replaceOne(run, target, f, reported[f], &res); err != nil {
			failed++
			res.Error = err.Error()
			run.Logf("error: %s: %v", f, err)
		} else {
			run.Logf("replaced %s (the previous file is kept as %s)", f, res.Backup)
		}
		sum.Files = append(sum.Files, res)
	}
	switch {
	case failed == len(files):
		return engine.Result{Summary: sum, Err: fmt.Errorf("none of the %d file(s) could be replaced", failed)}
	case failed > 0:
		return engine.Result{Status: engine.StatusWarning, Summary: sum}
	}
	return engine.Result{Summary: sum}
}

// replaceOne 覆盖一个源文件：核对源文件没改过；把原文件复制到恢复出来的文件旁边；
// 恢复出来的内容先写到源文件同目录下的临时文件，设好权限、属主和修改时间后改名替换。
// 写的是新文件，原来坏掉的数据块不再被引用。
func (s *Service) replaceOne(run *engine.Run, target, file string, rep *SuspectFile, res *ReplacedFile) error {
	src := restoredPath(target, file)
	dst := localPath(file)
	sfi, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("restored file: %w", err)
	}
	if !sfi.Mode().IsRegular() {
		return errors.New("the restored file is not a regular file")
	}
	if err := sourceUnchanged(dst, rep); err != nil {
		return errors.New("the source file was modified after the source check")
	}
	backup := src + replacedSuffix
	if _, err := os.Lstat(backup); err == nil {
		return errors.New("already replaced")
	}
	// 覆盖前把原文件复制一份；原文件可能读不了（坏道），这时只留一个空文件作标记，照样覆盖。
	// 副本（或标记）在，就说明这个文件覆盖过，不会被覆盖第二次；覆盖失败时删掉，可以重试
	mode, owner := sfi.Mode().Perm(), sfi
	if dfi, err := os.Lstat(dst); err == nil {
		if !dfi.Mode().IsRegular() {
			return errors.New("the source path is not a regular file")
		}
		mode, owner = dfi.Mode().Perm(), dfi
		if err := copyFile(dst, backup, 0o600); err != nil {
			_ = os.Remove(backup)
			res.BackupError = err.Error()
			run.Logf("warning: %s: keep a copy of the previous file: %v", file, err)
		} else {
			res.Backup = filepath.ToSlash(backup)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if res.Backup == "" {
		f, err := os.OpenFile(backup, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- 恢复目录里的标记
		if err != nil {
			return err
		}
		f.Close()
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".easybackup-replace-*")
	if err != nil {
		_ = os.Remove(backup)
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
			_ = os.Remove(backup)
			res.Backup = ""
		}
	}()
	in, err := os.Open(src) // #nosec G304 -- 恢复目录里本次恢复出来的文件，路径来自运行记录
	if err != nil {
		tmp.Close()
		return err
	}
	_, err = io.Copy(tmp, in)
	in.Close()
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	// 先改属主再改权限：有的文件系统（fnOS 的 ext4 带 ACL）改属主时会清掉组的权限位
	if err := sysinfo.CopyOwner(tmpName, owner); err != nil {
		run.Logf("warning: %s: keep the owner: %v", file, err)
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return err
	}
	if err := os.Chtimes(tmpName, time.Now(), sfi.ModTime()); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

// copyFile 把 src 复制成新文件 dst（dst 已存在时失败）。
func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src) // #nosec G304 -- 检查报告的源文件，调用方已核对在源目录下
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm) // #nosec G304 -- 恢复目录里的副本
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
