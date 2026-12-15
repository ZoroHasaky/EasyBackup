-- 备份任务、任务的目标、快照缓存（docs/03 §4、§11）。

-- +goose Up
CREATE TABLE plans (
    id             TEXT    NOT NULL PRIMARY KEY, -- UUID
    name           TEXT    NOT NULL UNIQUE,
    enabled        INTEGER NOT NULL DEFAULT 1,
    -- 源目录，相对于 EASYBACKUP_SOURCE_ROOT 的路径，JSON 数组
    sources_json   TEXT    NOT NULL CHECK (json_valid(sources_json)),
    -- 排除规则，restic 的 --exclude 语法，JSON 数组
    excludes_json  TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(excludes_json)),
    -- 排除缓存目录、不跨文件系统、忽略 inode 变化（docs/03 §4.1），JSON
    options_json   TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(options_json)),
    -- 5 段 cron 表达式；为空表示只手动运行
    cron           TEXT    NOT NULL DEFAULT '',
    -- 保留策略（docs/03 §4.3），JSON；全部为 0 表示不清理
    retention_json TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(retention_json)),
    -- 通知设置（M4），JSON
    notify_json    TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(notify_json)),
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);

-- 任务的目标仓库，position 是执行的先后顺序。仓库被任务引用时不能删除（docs/03 §3.5）
CREATE TABLE plan_targets (
    plan_id       TEXT    NOT NULL REFERENCES plans (id) ON DELETE CASCADE,
    repository_id TEXT    NOT NULL REFERENCES repositories (id),
    position      INTEGER NOT NULL,
    PRIMARY KEY (plan_id, repository_id)
);

CREATE INDEX plan_targets_repository_id ON plan_targets (repository_id);

-- 快照缓存（docs/03 §4.4）：以仓库里的为准，刷新时整体替换一个仓库的记录
CREATE TABLE snapshots (
    repository_id TEXT    NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    snapshot_id   TEXT    NOT NULL,
    short_id      TEXT    NOT NULL,
    time          INTEGER NOT NULL,
    hostname      TEXT    NOT NULL DEFAULT '',
    paths_json    TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(paths_json)),
    tags_json     TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(tags_json)),
    -- 由 eb-plan-<任务 ID> 标签得出；其他工具生成的快照为空
    plan_id       TEXT    NOT NULL DEFAULT '',
    -- 带 eb-keep 标签
    pinned        INTEGER NOT NULL DEFAULT 0,
    -- 生成这个快照的 backup 的汇总（restic 0.17 起快照里带），JSON；没有时为空对象
    summary_json  TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(summary_json)),
    PRIMARY KEY (repository_id, snapshot_id)
);

CREATE INDEX snapshots_plan_id ON snapshots (plan_id, time);

