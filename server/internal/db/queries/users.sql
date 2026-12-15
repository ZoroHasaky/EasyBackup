-- name: CountUsers :one
SELECT count(*) FROM users;

-- name: CreateUser :exec
INSERT INTO users (id, username, password_hash, password_changed_at, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = ?;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = ?;

-- name: GetOnlyUser :one
SELECT * FROM users ORDER BY created_at LIMIT 1;

-- name: UpdatePassword :exec
UPDATE users SET password_hash = ?, password_changed_at = ?, updated_at = ? WHERE id = ?;
