-- Keep this file ASCII-only: sqlc v1.31 miscomputes query offsets when comments contain multi-byte characters.

-- name: ListPlans :many
SELECT * FROM plans ORDER BY name;

-- name: GetPlan :one
SELECT * FROM plans WHERE id = ?;

-- name: CreatePlan :exec
INSERT INTO plans (id, name, enabled, sources_json, excludes_json, options_json, cron, retention_json, notify_json,
                   created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdatePlan :exec
UPDATE plans
SET name = ?, enabled = ?, sources_json = ?, excludes_json = ?, options_json = ?, cron = ?, retention_json = ?,
    notify_json = ?, updated_at = ?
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
