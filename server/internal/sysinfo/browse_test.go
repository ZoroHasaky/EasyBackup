package sysinfo

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCleanRel(t *testing.T) {
	for in, want := range map[string]string{"": "", "/": "", "photos/": "photos", "./photos//2024": "photos/2024", `a\b`: "a/b"} {
		if got, err := CleanRel(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"..", "a/../..", "a/../b"} {
		if _, err := CleanRel(bad); !errors.Is(err, ErrBadPath) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestBrowse(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	for _, d := range []string{"photos/2024", "docs", "empty"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o644)
	// 指向根目录之外的符号链接不列出、不能进入；用相对路径指向里面的可以（os.Root 不接受绝对路径的符号链接）。
	// Windows 上没有权限建符号链接时跳过这部分
	symlinks := os.Symlink(outside, filepath.Join(root, "escape")) == nil
	if symlinks {
		os.Symlink("docs", filepath.Join(root, "inside"))
	}

	clean, list, err := Browse(root, "")
	if err != nil || clean != "" {
		t.Fatal(clean, err)
	}
	names := map[string]Entry{}
	for _, e := range list {
		names[e.Name] = e
	}
	if _, ok := names["file.txt"]; ok {
		t.Fatal("file listed")
	}
	if !names["photos"].HasChildren || names["empty"].HasChildren || names["photos"].Path != "photos" {
		t.Fatalf("%+v", list)
	}
	if symlinks {
		if _, ok := names["escape"]; ok {
			t.Fatal("symlink escaping the root listed")
		}
		if _, ok := names["inside"]; !ok {
			t.Fatal("symlink inside the root not listed")
		}
		if _, _, err := Browse(root, "escape"); err == nil {
			t.Fatal("entered a symlink escaping the root")
		}
	}
	if _, list, _ := Browse(root, "photos"); len(list) != 1 || list[0].Path != "photos/2024" {
		t.Fatalf("%+v", list)
	}
	if _, _, err := Browse(root, "missing"); !errors.Is(err, ErrDirNotFound) {
		t.Fatal(err)
	}
	if _, _, err := Browse(root, "file.txt"); !errors.Is(err, ErrDirNotFound) {
		t.Fatal(err)
	}
	if _, _, err := Browse(root, "../x"); !errors.Is(err, ErrBadPath) {
		t.Fatal(err)
	}
}
