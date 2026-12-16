-- Keep this file ASCII-only: sqlc v1.31 miscomputes query offsets when comments contain multi-byte characters.

-- name: CreateAPIToken :exec
INSERT INTO api_tokens (id, name, token_hash, prefix, created_at) VALUES (?, ?, ?, ?, ?);

-- name: ListAPITokens :many
SELECT id, name, prefix, created_at, last_used_at FROM api_tokens ORDER BY created_at;

-- name: GetAPITokenByHash :one
SELECT * FROM api_tokens WHERE token_hash = ?;

-- name: TouchAPIToken :exec
UPDATE api_tokens SET last_used_at = ? WHERE id = ?;

-- name: DeleteAPIToken :execrows
DELETE FROM api_tokens WHERE id = ?;

-- name: CountAPITokens :one
SELECT COUNT(*) FROM api_tokens;
