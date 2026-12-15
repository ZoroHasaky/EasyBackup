-- 通知渠道（docs/03 §10、§11）。secret_enc 的附加认证数据是 notify_channels:<ID>:secret。

-- +goose Up
CREATE TABLE notify_channels (
    id          TEXT    NOT NULL PRIMARY KEY, -- UUID
    name        TEXT    NOT NULL UNIQUE,
    -- smtp，或 Webhook 的预设 wecom、dingtalk、feishu、bark、telegram、ntfy，或自定义的 webhook
    type        TEXT    NOT NULL CHECK (type IN ('smtp', 'wecom', 'dingtalk', 'feishu', 'bark', 'telegram', 'ntfy', 'webhook')),
    -- 不敏感的字段（服务器、端口、发件人、收件人、主题、请求体模板……），JSON
    config_json TEXT    NOT NULL CHECK (json_valid(config_json)),
    -- 敏感的字段（密码、带 key 的 Webhook 地址、令牌、加签密钥、请求头），JSON 加密后的密文
    secret_enc  BLOB    NOT NULL,
    enabled     INTEGER NOT NULL DEFAULT 1,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
