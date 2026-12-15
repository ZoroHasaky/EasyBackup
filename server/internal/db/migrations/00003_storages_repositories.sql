-- 存储与仓库（docs/03 §2、§3、§11）。*_enc 是用主密钥加密的密文（docs/03 §8.3），
-- 附加认证数据是“表名:记录 ID:字段名”。

-- +goose Up
CREATE TABLE storages (
    id          TEXT    NOT NULL PRIMARY KEY, -- UUID
    name        TEXT    NOT NULL UNIQUE,
    -- s3、webdav、openlist、rclone
    type        TEXT    NOT NULL CHECK (type IN ('s3', 'webdav', 'openlist', 'rclone')),
    -- 不敏感的字段（Endpoint、Bucket、地址、用户名……），JSON
    config_json TEXT    NOT NULL CHECK (json_valid(config_json)),
    -- 敏感的字段（Secret Key、密码、整段 rclone 配置），JSON 加密后的密文
    secret_enc  BLOB    NOT NULL,
    -- 桶里的前缀或网盘里的目录，仓库路径接在它后面
    base_path   TEXT    NOT NULL DEFAULT '',
    proxy       TEXT    NOT NULL DEFAULT '',
    -- rclone 类存储的请求速率上限，每秒请求数，0 表示不限
    tps_limit   REAL    NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE TABLE repositories (
    id                 TEXT    NOT NULL PRIMARY KEY, -- UUID
    name               TEXT    NOT NULL UNIQUE,
    storage_id         TEXT    NOT NULL REFERENCES storages (id),
    -- 存储的基础路径下的仓库路径
    path               TEXT    NOT NULL,
    password_enc       BLOB    NOT NULL,
    -- restic 的仓库 ID（init 或 cat config 时取得）
    repo_id            TEXT    NOT NULL DEFAULT '',
    -- 限速、连接数、包大小（docs/03 §3.2），JSON
    options_json       TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(options_json)),
    prune_cron         TEXT    NOT NULL DEFAULT '',
    check_cron         TEXT    NOT NULL DEFAULT '',
    check_read_percent INTEGER NOT NULL DEFAULT 0,
    -- 最近一次统计（restic stats），JSON；还没有统计过时为空对象
    stats_json         TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(stats_json)),
    stats_at           INTEGER,
    last_check_at      INTEGER,
    last_check_status  TEXT    NOT NULL DEFAULT '',
    -- 最近一次下载恢复凭据的时间；为空时概览页提示
    kit_downloaded_at  INTEGER,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL,
    -- 同一个存储下的同一个路径只能有一个仓库记录
    UNIQUE (storage_id, path)
);

CREATE INDEX repositories_storage_id ON repositories (storage_id);
