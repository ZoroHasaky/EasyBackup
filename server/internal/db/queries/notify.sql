-- name: ListNotifyChannels :many
SELECT * FROM notify_channels ORDER BY name;

-- name: GetNotifyChannel :one
SELECT * FROM notify_channels WHERE id = ?;

-- name: CreateNotifyChannel :exec
INSERT INTO notify_channels (id, name, type, config_json, secret_enc, enabled, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateNotifyChannel :exec
UPDATE notify_channels
SET name = ?, config_json = ?, secret_enc = ?, enabled = ?, updated_at = ?
WHERE id = ?;

-- name: SetNotifyChannelEnabled :execrows
UPDATE notify_channels SET enabled = ?, updated_at = ? WHERE id = ?;

-- name: DeleteNotifyChannel :execrows
DELETE FROM notify_channels WHERE id = ?;
