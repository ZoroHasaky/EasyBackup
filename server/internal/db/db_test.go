package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"easybackup/internal/db/store"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// migrationsFS 返回 n 个迁移，第 i 个创建表 a、b、c……
func migrationsFS(n int) fstest.MapFS {
	fs := fstest.MapFS{}
	for i := 0; i < n; i++ {
		sql := fmt.Sprintf("-- +goose Up\nCREATE TABLE %c (id INTEGER PRIMARY KEY);\n", 'a'+i)
		fs[fmt.Sprintf("%05d_t.sql", i+1)] = &fstest.MapFile{Data: []byte(sql)}
	}
	return fs
}

func putParams(key, value string) store.PutSettingParams {
	return store.PutSettingParams{Key: key, Value: value, UpdatedAt: 1}
}

// clock 每次调用前进一分钟，让备份文件名各不相同
func clock() func() time.Time {
	t := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	return func() time.Time { t = t.Add(time.Minute); return t }
}

func backups(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "backups"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestOpenCreatesAndMigrates(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sub", "easybackup.db")
	d, err := Open(ctx, path, quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	var mode string
	if err := d.sql.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode %q (err %v)", mode, err)
	}
	var fk int
	if err := d.sql.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys %d (err %v)", fk, err)
	}
	if err := d.CheckWritable(ctx); err != nil {
		t.Fatal(err)
	}
	if b := backups(t, filepath.Dir(path)); len(b) != 0 {
		t.Fatalf("fresh database should not be backed up, got %v", b)
	}
}

func TestFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 没有 Unix 文件权限")
	}
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "data", "easybackup.db")
	d, err := open(ctx, path, migrationsFS(1), quiet, clock())
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, err = open(ctx, path, migrationsFS(2), quiet, clock()) // 触发备份
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	b := backups(t, filepath.Dir(path))
	for _, p := range []string{path, path + "-wal", filepath.Join(filepath.Dir(path), "backups", b[0])} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, want 0600", filepath.Base(p), st.Mode().Perm())
		}
	}
	st, err := os.Stat(filepath.Dir(path))
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("data dir mode %v (err %v), want 0700", st.Mode().Perm(), err)
	}
}

func TestSettings(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "easybackup.db"), quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	var name string
	if err := d.GetSetting(ctx, "server.name", &name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing setting: err %v", err)
	}
	for _, v := range []string{"我的家", "老家"} {
		if err := d.PutSetting(ctx, "server.name", v); err != nil {
			t.Fatal(err)
		}
		if err := d.GetSetting(ctx, "server.name", &name); err != nil || name != v {
			t.Fatalf("got %q (err %v), want %q", name, err, v)
		}
	}
	// 设置值必须是合法 JSON
	if err := d.Queries().PutSetting(ctx, putParams("bad", "{")); err == nil {
		t.Fatal("invalid JSON should be rejected by the CHECK constraint")
	}
}

func TestTxRollsBack(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "easybackup.db"), quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	boom := errors.New("boom")
	err = d.Tx(ctx, func(q *store.Queries) error {
		if err := q.PutSetting(ctx, putParams("k", `1`)); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
	var v int
	if err := d.GetSetting(ctx, "k", &v); !errors.Is(err, ErrNotFound) {
		t.Fatalf("write should have been rolled back, err %v v %d", err, v)
	}
}

func TestBackupBeforeMigrationKeepsThree(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "easybackup.db")
	now := clock()

	d, err := open(ctx, path, migrationsFS(1), quiet, now)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if b := backups(t, dir); len(b) != 0 {
		t.Fatalf("no backup expected on first migration, got %v", b)
	}

	// 两次升级各备份一次，备份的是升级前的版本
	for n := 2; n <= 3; n++ {
		d, err := open(ctx, path, migrationsFS(n), quiet, now)
		if err != nil {
			t.Fatal(err)
		}
		d.Close()
	}
	b := backups(t, dir)
	if len(b) != 2 || !strings.HasSuffix(b[0], "-v1.db") || !strings.HasSuffix(b[1], "-v2.db") {
		t.Fatalf("backups %v", b)
	}

	// 没有待执行的迁移时不备份
	d, err = open(ctx, path, migrationsFS(3), quiet, now)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if b := backups(t, dir); len(b) != 2 {
		t.Fatalf("backups %v", b)
	}

	// 制造更多旧备份，再升级一次，只保留最近 3 份
	for _, name := range []string{"easybackup-20200101T000000Z-v1.db", "easybackup-20210101T000000Z-v1.db"} {
		if err := os.WriteFile(filepath.Join(dir, "backups", name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, err = open(ctx, path, migrationsFS(4), quiet, now)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	b = backups(t, dir)
	if len(b) != keepBackups || !strings.HasSuffix(b[2], "-v3.db") || strings.HasPrefix(b[0], "easybackup-202001") || strings.HasPrefix(b[0], "easybackup-202101") {
		t.Fatalf("backups after pruning %v", b)
	}

	// 备份文件是可以打开的完整数据库
	bk, err := open(ctx, filepath.Join(dir, "backups", b[2]), migrationsFS(3), quiet, now)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := bk.sql.QueryRowContext(ctx, "SELECT count(*) FROM c").Scan(&n); err != nil {
		t.Fatalf("backup is missing table c: %v", err)
	}
	bk.Close()
}

func TestRefuseNewerSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "easybackup.db")
	d, err := open(ctx, path, migrationsFS(2), quiet, clock())
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	_, err = open(ctx, path, migrationsFS(1), quiet, clock())
	if err == nil || !strings.Contains(err.Error(), "newer than this build") {
		t.Fatalf("expected downgrade error, got %v", err)
	}
}
