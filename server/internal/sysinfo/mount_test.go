package sysinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestListDirs(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"photos", "docs"} {
		os.Mkdir(filepath.Join(root, d), 0o755)
	}
	os.WriteFile(filepath.Join(root, "file.txt"), nil, 0o644)
	dirs, err := ListDirs(root)
	if err != nil || len(dirs) != 2 || dirs[0].Name != "docs" || dirs[1].Name != "photos" {
		t.Fatalf("%+v %v", dirs, err)
	}
	if dirs, err := ListDirs(filepath.Join(root, "missing")); err != nil || len(dirs) != 0 {
		t.Fatalf("missing root: %+v %v", dirs, err)
	}
	if !Writable(root) || Writable(filepath.Join(root, "missing")) {
		t.Fatal("writable")
	}
}
