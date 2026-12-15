-- Keep this file ASCII-only: sqlc v1.31 miscomputes query offsets when comments contain multi-byte characters.

-- name: DeleteRepositorySnapshots :exec
DELETE FROM snapshots WHERE repository_id = ?;

-- name: InsertSnapshot :exec
INSERT INTO snapshots (repository_id, snapshot_id, short_id, time, hostname, paths_json, tags_json, plan_id, pinned,
                       summary_json)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListRepositorySnapshots :many
SELECT * FROM snapshots WHERE repository_id = ? ORDER BY time DESC;

-- name: ListPlanSnapshots :many
SELECT * FROM snapshots WHERE plan_id = ? ORDER BY time DESC;

-- name: GetSnapshot :one
SELECT * FROM snapshots WHERE repository_id = ? AND snapshot_id = ?;

-- name: ListGroupRuns :many
SELECT * FROM runs WHERE group_id = ? ORDER BY queued_at;

-- name: LastPlanGroup :one
SELECT group_id FROM runs WHERE plan_id = ? AND kind = 'backup' AND group_id IS NOT NULL ORDER BY queued_at DESC LIMIT 1;
