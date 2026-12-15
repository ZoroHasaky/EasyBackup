-- name: ListRepositories :many
SELECT * FROM repositories ORDER BY name;

-- name: GetRepository :one
SELECT * FROM repositories WHERE id = ?;

-- name: CreateRepository :exec
INSERT INTO repositories (id, name, storage_id, path, password_enc, repo_id, options_json, prune_cron, check_cron,
                          check_read_percent, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateRepository :exec
UPDATE repositories
SET name = ?, options_json = ?, prune_cron = ?, check_cron = ?, check_read_percent = ?, updated_at = ?
WHERE id = ?;

-- name: UpdateRepositoryStats :exec
UPDATE repositories SET stats_json = ?, stats_at = ? WHERE id = ?;

-- name: MarkKitDownloaded :exec
UPDATE repositories SET kit_downloaded_at = ? WHERE id = ?;

-- name: DeleteRepository :execrows
DELETE FROM repositories WHERE id = ?;

-- name: UpdateRepositoryCheck :exec
UPDATE repositories SET last_check_at = ?, last_check_status = ? WHERE id = ?;
