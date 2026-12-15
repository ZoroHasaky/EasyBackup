-- name: ListStorages :many
SELECT * FROM storages ORDER BY name;

-- name: GetStorage :one
SELECT * FROM storages WHERE id = ?;

-- name: CreateStorage :exec
INSERT INTO storages (id, name, type, config_json, secret_enc, base_path, proxy, tps_limit, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateStorage :exec
UPDATE storages
SET name = ?, config_json = ?, secret_enc = ?, base_path = ?, proxy = ?, tps_limit = ?, updated_at = ?
WHERE id = ?;

-- name: UpdateStorageSecret :exec
UPDATE storages SET secret_enc = ?, updated_at = ? WHERE id = ?;

-- name: DeleteStorage :execrows
DELETE FROM storages WHERE id = ?;

-- name: CountRepositoriesByStorage :many
SELECT storage_id, count(*) AS n FROM repositories GROUP BY storage_id;
