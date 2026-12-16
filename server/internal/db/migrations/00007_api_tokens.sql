-- API 令牌（docs/03 §9、§11）：用 Authorization: Bearer 调用接口。令牌只存 SHA-256 哈希，生成时显示一次。

-- +goose Up
CREATE TABLE api_tokens (
    id           TEXT    NOT NULL PRIMARY KEY, -- UUID
    name         TEXT    NOT NULL UNIQUE,
    token_hash   BLOB    NOT NULL UNIQUE,
    -- 令牌的前几个字符，列表里用来辨认是哪一个
    prefix       TEXT    NOT NULL,
    created_at   INTEGER NOT NULL,
    -- 最后一次使用的时间，最多每 5 分钟更新一次；没用过时为 NULL
    last_used_at INTEGER
);
