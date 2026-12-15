-- Keep this file ASCII-only: sqlc v1.31 miscomputes query offsets when comments contain multi-byte characters.
-- Do not mix ? and sqlc.arg() in one statement; statements that need named args use sqlc.arg() only.

-- name: CreateRun :exec
INSERT INTO runs (id, kind, trigger, plan_id, repository_id, group_id, status, queued_at, log_file)
VALUES (?, ?, ?, ?, ?, ?, 'queued', ?, ?);

-- name: StartRun :exec
UPDATE runs SET status = 'running', started_at = ? WHERE id = ? AND status = 'queued';

-- name: FinishRun :exec
UPDATE runs SET status = ?, finished_at = ?, snapshot_id = ?, summary_json = ?, error = ? WHERE id = ?;

-- name: GetRun :one
SELECT * FROM runs WHERE id = ?;

-- Runs left queued or running by a previous process become interrupted (docs/03 5.3).
-- name: InterruptLeftoverRuns :execrows
UPDATE runs SET status = 'interrupted', finished_at = sqlc.arg(now), error = sqlc.arg(error)
WHERE status IN ('queued', 'running');

-- name: ListRuns :many
SELECT * FROM runs
WHERE (sqlc.arg(kind) = '' OR kind = sqlc.arg(kind))
  AND (sqlc.arg(status) = '' OR status = sqlc.arg(status))
  AND (sqlc.arg(repository_id) = '' OR repository_id = sqlc.arg(repository_id))
  AND (sqlc.arg(plan_id) = '' OR plan_id = sqlc.arg(plan_id))
  AND (sqlc.arg(before) = 0 OR queued_at < sqlc.arg(before))
ORDER BY queued_at DESC
LIMIT sqlc.arg(lim);

-- Run logs and records older than the retention period (docs/03 11).
-- name: ListOldRuns :many
SELECT id, log_file FROM runs WHERE finished_at IS NOT NULL AND finished_at < ? AND status NOT IN ('queued', 'running');

-- name: DeleteRun :exec
DELETE FROM runs WHERE id = ?;

-- Finished runs per status since a time (overview, docs/04 2.4).
-- name: CountRunsSince :many
SELECT status, count(*) AS n FROM runs WHERE finished_at >= ? GROUP BY status;

-- name: ListActiveRuns :many
SELECT * FROM runs WHERE status IN ('queued', 'running') ORDER BY queued_at;
