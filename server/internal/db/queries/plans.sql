-- Keep this file ASCII-only: sqlc v1.31 miscomputes query offsets when comments contain multi-byte characters.

-- name: ListPlans :many
SELECT * FROM plans ORDER BY name;

-- name: GetPlan :one
SELECT * FROM plans WHERE id = ?;

-- name: CreatePlan :exec
INSERT INTO plans (id, name, enabled, sources_json, excludes_json, options_json, cron, retention_json, notify_json,
                   scrub_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdatePlan :exec
UPDATE plans
SET name = ?, enabled = ?, sources_json = ?, excludes_json = ?, options_json = ?, cron = ?, retention_json = ?,
    notify_json = ?, scrub_json = ?, updated_at = ?
WHERE id = ?;

-- name: SetPlanEnabled :exec
UPDATE plans SET enabled = ?, updated_at = ? WHERE id = ?;

-- name: DeletePlan :execrows
DELETE FROM plans WHERE id = ?;

-- name: ListPlanTargets :many
SELECT * FROM plan_targets ORDER BY plan_id, position;

-- name: ListTargetsOfPlan :many
SELECT * FROM plan_targets WHERE plan_id = ? ORDER BY position;

-- name: DeletePlanTargets :exec
DELETE FROM plan_targets WHERE plan_id = ?;

-- name: AddPlanTarget :exec
INSERT INTO plan_targets (plan_id, repository_id, position) VALUES (?, ?, ?);

-- name: CountPlansByRepository :many
SELECT repository_id, count(*) AS n FROM plan_targets GROUP BY repository_id;

-- name: CountPlansOfRepository :one
SELECT count(*) FROM plan_targets WHERE repository_id = ?;

-- name: SetPlanScrub :exec
UPDATE plans SET scrub_json = ?, updated_at = ? WHERE id = ?;

-- name: ListScrubIgnores :many
SELECT * FROM scrub_ignores WHERE plan_id = ? ORDER BY path;

-- name: UpsertScrubIgnore :exec
INSERT INTO scrub_ignores (id, plan_id, path, size, mtime, created_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (plan_id, path) DO UPDATE SET size = excluded.size, mtime = excluded.mtime, created_at = excluded.created_at;

-- name: DeleteScrubIgnore :execrows
DELETE FROM scrub_ignores WHERE plan_id = ? AND id = ?;

-- Latest scrub run of a plan (docs/05 14.5).
-- name: LastScrubRun :one
SELECT * FROM runs WHERE plan_id = ? AND kind = 'scrub' ORDER BY queued_at DESC LIMIT 1;

-- name: ListLastScrubRuns :many
SELECT r.* FROM runs r
JOIN (SELECT plan_id, max(queued_at) AS q FROM runs WHERE kind = 'scrub' AND plan_id IS NOT NULL GROUP BY plan_id) m
  ON r.plan_id = m.plan_id AND r.queued_at = m.q
WHERE r.kind = 'scrub';
