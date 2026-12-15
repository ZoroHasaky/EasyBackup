-- 管理员与会话（docs/03 §9、§11）。首版只有一个管理员。

-- +goose Up
CREATE TABLE users (
    id                  TEXT    NOT NULL PRIMARY KEY, -- UUID
    -- 小写字母、数字和 . _ -，3～32 位，登录时不区分大小写（入库前转为小写）
    username            TEXT    NOT NULL UNIQUE,
    password_hash       TEXT    NOT NULL,
    password_changed_at INTEGER NOT NULL,
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);

-- 令牌只存 SHA-256 哈希。访问时滑动续期：remember 为 1 时 30 天，否则 7 天
CREATE TABLE sessions (
    id           TEXT    NOT NULL PRIMARY KEY, -- UUID
    user_id      TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash   BLOB    NOT NULL UNIQUE,
    remember     INTEGER NOT NULL DEFAULT 0,
    user_agent   TEXT    NOT NULL,
    ip           TEXT    NOT NULL,
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL
);

CREATE INDEX sessions_user_id ON sessions (user_id);
CREATE INDEX sessions_expires_at ON sessions (expires_at);
