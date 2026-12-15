-- 迁移只向前执行，已发布的迁移文件不再修改（docs/02 §7），所以不写 Down。
-- 时间一律存 UTC 毫秒时间戳。

-- +goose Up
-- 实例名、并发上限、日志保留天数、维护通知的渠道等设置（docs/03 §11）
CREATE TABLE settings (
    key        TEXT    NOT NULL PRIMARY KEY,
    value      TEXT    NOT NULL CHECK (json_valid(value)),
    updated_at INTEGER NOT NULL
);
