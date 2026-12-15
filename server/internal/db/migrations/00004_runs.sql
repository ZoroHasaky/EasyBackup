-- 运行记录（docs/03 §11）。每次操作（备份、恢复、清理、校验、自检）一条；一次任务运行备份到多个目标时，
-- 每个目标一条，用 group_id 关联。日志不进数据库，在 data/logs/runs/<运行 ID>.log。

-- +goose Up
CREATE TABLE runs (
    id            TEXT    NOT NULL PRIMARY KEY, -- UUID
    kind          TEXT    NOT NULL CHECK (kind IN ('backup', 'restore', 'prune', 'check', 'selftest')),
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

CREATE INDEX runs_queued_at ON runs (queued_at);
CREATE INDEX runs_repository_id ON runs (repository_id, queued_at);
CREATE INDEX runs_plan_id ON runs (plan_id, queued_at);
CREATE INDEX runs_status ON runs (status);
