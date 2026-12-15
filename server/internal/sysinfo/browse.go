package sysinfo

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"easybackup/internal/apierr"
)

// 目录浏览的错误
var (
	ErrDirNotFound = apierr.NotFound("directory not found")
	ErrBadPath     = apierr.BadRequest("path must stay inside the root directory").WithDetails(map[string]any{"field": "path"})
)

// CleanRel 规范化相对于根目录的路径：分隔符统一成 /，去掉多余的 . 和 /，根目录本身是空串。
// 含有 .. 的路径直接拒绝，不靠规范化把它挡在根目录内，免得用户以为选的是别的目录。
func CleanRel(rel string) (string, error) {
	rel = strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/")
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return "", ErrBadPath
		}
	}
	c := strings.TrimPrefix(path.Clean("/"+rel), "/")
	return c, nil
}

func rootName(rel string) string {
	if rel == "" {
		return "."
	}
	return rel
}

// ResolveDir 确认 rel 是根目录内的一个目录（符号链接只跟随到根目录内），返回规范化的相对路径和绝对路径。
func ResolveDir(root, rel string) (clean, abs string, err error) {
	clean, err = CleanRel(rel)
	if err != nil {
		return "", "", err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", "", ErrDirNotFound
	}
	defer r.Close()
	fi, err := r.Stat(rootName(clean))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", "", ErrDirNotFound
	case err != nil:
		// os.Root 拒绝逃出根目录的路径（包括指向外面的符号链接）
		return "", "", ErrBadPath
	case !fi.IsDir():
		return "", "", ErrDirNotFound
	}
	return clean, filepath.Join(root, filepath.FromSlash(clean)), nil
}

// Entry 是目录浏览的一项。
type Entry struct {
	Name        string
	Path        string
	ReadOnly    bool
	HasChildren bool
}

// Browse 列出根目录下 rel 的子目录，按名称排序（docs/03 §12：路径规范化、不跟随指向根目录之外的符号链接）。
func Browse(root, rel string) (string, []Entry, error) {
	clean, abs, err := ResolveDir(root, rel)
	if err != nil {
		return "", nil, err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", nil, ErrDirNotFound
	}
	defer r.Close()
	fsys := r.FS()
	list, err := fs.ReadDir(fsys, rootName(clean))
	if err != nil {
		return "", nil, err
	}
	out := []Entry{}
	for _, e := range list {
		child := path.Join(clean, e.Name())
		if !isDir(fsys, e, child) {
			continue
		}
		out = append(out, Entry{
			Name: e.Name(), Path: child, ReadOnly: readOnly(filepath.Join(abs, e.Name())), HasChildren: hasSubdir(fsys, child),
		})
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return clean, out, nil
}

// isDir 判断一项是不是目录。符号链接用 os.Root 的 Stat 跟随，指向根目录之外的会失败，当作不是目录。
// os.Root 不跟随绝对路径的符号链接，即使它指向根目录里面，所以这种也不列出。
func isDir(fsys fs.FS, e fs.DirEntry, child string) bool {
	if e.IsDir() {
		return true
	}
	if e.Type()&fs.ModeSymlink == 0 {
		return false
	}
	fi, err := fs.Stat(fsys, child)
	return err == nil && fi.IsDir()
}

// hasSubdir 看目录下有没有子目录，最多看 256 项，界面上只用来决定显不显示展开箭头。
func hasSubdir(fsys fs.FS, dir string) bool {
	f, err := fsys.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	rd, ok := f.(fs.ReadDirFile)
	if !ok {
		return false
	}
	list, _ := rd.ReadDir(256)
	for _, e := range list {
		if isDir(fsys, e, path.Join(dir, e.Name())) {
			return true
		}
	}
	return false
}
