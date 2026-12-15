// Package db 打开 SQLite 数据库并执行迁移（docs/02 §6、docs/03 §11）。
//
// 数据库使用 WAL 模式。迁移只向前执行；有待执行的迁移时先把数据库备份到 backups/，保留最近 3 份（docs/02 §6）。
// 查询代码由 sqlc 生成，在 store 子包中。
package db

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // 纯 Go 驱动，镜像用 CGO_ENABLED=0 编译（docs/02 ADR-10）

	"easybackup/internal/db/store"
)

//go:embed migrations/*.sql
var migrations embed.FS

const keepBackups = 3

// ErrNotFound 表示查询的记录不存在。
var ErrNotFound = errors.New("not found")

type DB struct {
	sql  *sql.DB
	q    *store.Queries
	path string
	log  *slog.Logger
	now  func() time.Time
}

// Open 打开（必要时创建）数据库并执行全部待执行的迁移。
func Open(ctx context.Context, path string, log *slog.Logger) (*DB, error) {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	return open(ctx, path, sub, log, time.Now)
}

func open(ctx context.Context, path string, fsys fs.FS, log *slog.Logger, now func() time.Time) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	// 数据库里有密码哈希和加密后的仓库密码和存储凭据。先以 0600 创建文件，SQLite 创建的 -wal、-shm 文件会沿用同样的权限
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	f.Close()
	// _txlock=immediate：写事务一开始就拿写锁，避免两个事务都从读锁升级时出现 SQLITE_BUSY
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(NORMAL)&_txlock=immediate"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(4)
	d := &DB{sql: sqlDB, q: store.New(sqlDB), path: path, log: log, now: now}
	if err := d.init(ctx, fsys); err != nil {
		sqlDB.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) init(ctx context.Context, fsys fs.FS) error {
	var mode string
	if err := d.sql.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return fmt.Errorf("open %s: %w", d.path, err)
	}
	if mode != "wal" {
		return fmt.Errorf("open %s: journal_mode is %q, want wal", d.path, mode)
	}

	provider, err := goose.NewProvider(goose.DialectSQLite3, d.sql, fsys)
	if err != nil {
		return err
	}
	current, err := provider.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	var latest int64
	for _, s := range provider.ListSources() {
		latest = max(latest, s.Version)
	}
	if current > latest {
		return fmt.Errorf("database schema version %d is newer than this build supports (%d); "+
			"downgrading is not supported, restore a backup from %s or upgrade the image",
			current, latest, d.backupDir())
	}
	if current == latest {
		return nil
	}
	if current > 0 {
		if err := d.backup(ctx, current); err != nil {
			return fmt.Errorf("backup before migration: %w", err)
		}
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	for _, r := range results {
		d.log.Info("database migrated", "version", r.Source.Version, "file", r.Source.Path, "ms", r.Duration.Milliseconds())
	}
	return nil
}

func (d *DB) backupDir() string { return filepath.Join(filepath.Dir(d.path), "backups") }

// backup 用 VACUUM INTO 生成一致的数据库副本，再删除较早的备份，只保留最近 keepBackups 份。
func (d *DB) backup(ctx context.Context, version int64) error {
	dir := d.backupDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// 文件名以时间开头，按名称排序就是按时间排序
	name := fmt.Sprintf("easybackup-%s-v%d.db", d.now().UTC().Format("20060102T150405Z"), version)
	dst := filepath.Join(dir, name)
	if _, err := d.sql.ExecContext(ctx, "VACUUM INTO ?", dst); err != nil {
		return err
	}
	if err := os.Chmod(dst, 0o600); err != nil {
		return err
	}
	d.log.Info("database backed up", "file", dst)

	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var backups []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "easybackup-") && strings.HasSuffix(e.Name(), ".db") {
			backups = append(backups, e.Name())
		}
	}
	slices.Sort(backups)
	for len(backups) > keepBackups {
		if err := os.Remove(filepath.Join(dir, backups[0])); err != nil {
			return err
		}
		backups = backups[1:]
	}
	return nil
}

func (d *DB) Close() error { return d.sql.Close() }

// Queries 返回不在事务中的查询。
func (d *DB) Queries() *store.Queries { return d.q }

// Sql 返回底层的连接，只给测试和 sqlc 表达不了的语句用。
func (d *DB) Sql() *sql.DB { return d.sql }

// Tx 在一个写事务中执行 fn。fn 返回错误时回滚。
func (d *DB) Tx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(d.q.WithTx(tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// CheckWritable 尝试拿写锁，供健康检查使用。只读挂载或文件权限错误时返回错误。
func (d *DB) CheckWritable(ctx context.Context) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	return tx.Rollback()
}

// GetSetting 把设置项解码到 v。设置项不存在时返回 ErrNotFound。
func (d *DB) GetSetting(ctx context.Context, key string, v any) error {
	raw, err := d.q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), v)
}

// PutSetting 保存设置项，值编码为 JSON。
func (d *DB) PutSetting(ctx context.Context, key string, v any) error {
	return PutSettingWith(ctx, d.q, d.now(), key, v)
}

// PutSettingWith 用给定的查询（通常在事务中）保存设置项。
func PutSettingWith(ctx context.Context, q *store.Queries, now time.Time, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return q.PutSetting(ctx, store.PutSettingParams{Key: key, Value: string(raw), UpdatedAt: now.UnixMilli()})
}
