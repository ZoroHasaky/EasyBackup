-- 源文件检查（docs/05 §14）：运行类型 scrub、任务的检查设置、用户标为“忽略”的文件。

-- +goose Up
-- SQLite 不能修改 CHECK 约束，重建 runs 表。没有别的表引用 runs
CREATE TABLE runs_new (
    id            TEXT    NOT NULL PRIMARY KEY, -- UUID
    kind          TEXT    NOT NULL CHECK (kind IN ('backup', 'restore', 'prune', 'check', 'selftest', 'scrub')),
    trigger       TEXT    NOT NULL CHECK (trigger IN ('schedule', 'manual')),
    plan_id       TEXT,
    repository_id TEXT,
    group_id      TEXT,
    status        TEXT    NOT NULL CHECK (status IN ('queued', 'running', 'success', 'warning', 'failed', 'cancelled', 'interrupted')),
    queued_at     INTEGER NOT NULL,
    started_at    INTEGER,
    finished_at   INTEGER,
    snapshot_id   TEXT    NOT NULL DEFAULT '',
    -- 各类操作自己的汇总（restic 的 summary，自检各步的结果……），JSON
    summary_json  TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(summary_json)),
    error         TEXT    NOT NULL DEFAULT '',
    log_file      TEXT    NOT NULL DEFAULT ''
);
INSERT INTO runs_new SELECT id, kind, trigger, plan_id, repository_id, group_id, status, queued_at, started_at,
                            finished_at, snapshot_id, summary_json, error, log_file FROM runs;
DROP TABLE runs;
ALTER TABLE runs_new RENAME TO runs;
CREATE INDEX runs_queued_at ON runs (queued_at);
CREATE INDEX runs_repository_id ON runs (repository_id, queued_at);
CREATE INDEX runs_plan_id ON runs (plan_id, queued_at);
CREATE INDEX runs_status ON runs (status);

-- 检查设置：启用、cron、在哪个目标仓库上做（docs/05 §14.4），JSON；空对象表示没有设置过（关闭）
ALTER TABLE plans ADD COLUMN scrub_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(scrub_json));

-- 用户标为“忽略”的疑似损坏的文件：记下标记时的大小和修改时间，元数据变了以后重新参与检查（docs/05 §14.5）
CREATE TABLE scrub_ignores (
    id         TEXT    NOT NULL PRIMARY KEY, -- UUID
    plan_id    TEXT    NOT NULL REFERENCES plans (id) ON DELETE CASCADE,
    path       TEXT    NOT NULL, -- 快照里的绝对路径（/sources/...）
    size       INTEGER NOT NULL,
    mtime      TEXT    NOT NULL, -- RFC 3339，纳秒精度，和 restic 的输出一致
    created_at INTEGER NOT NULL,
    UNIQUE (plan_id, path)
);
