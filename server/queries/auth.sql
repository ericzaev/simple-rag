-- name: CountUsers :one
SELECT count(*) FROM users;

-- name: LockBootstrap :exec
SELECT pg_advisory_xact_lock(hashtext('bootstrap_admin'));

-- Serializes every change that could leave the instance without an active Admin.
-- name: LockAdmins :exec
SELECT pg_advisory_xact_lock(hashtext('active_admins'));

-- name: CountActiveAdmins :one
SELECT count(*) FROM users WHERE role = 'admin' AND status = 'active';

-- name: CreateUser :one
INSERT INTO users (email, password_hash, role, status, invite_token_hash, invite_expires_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (email) DO NOTHING
RETURNING *;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE email = $1;

-- name: GetUser :one
SELECT * FROM users WHERE id = $1;

-- name: GetUserForUpdate :one
SELECT * FROM users WHERE id = $1 FOR UPDATE;

-- name: ListUsers :many
SELECT * FROM users
WHERE sqlc.narg(cursor)::uuid IS NULL OR id > sqlc.narg(cursor)::uuid
ORDER BY id
LIMIT sqlc.arg(lim);

-- name: UpdateUser :one
UPDATE users SET role = $2, status = $3, updated_at = now()
WHERE id = $1
RETURNING *;

-- Activates an invited User; no row means the token is unknown, used, expired or revoked.
-- name: AcceptInvite :one
UPDATE users SET password_hash = $2, status = 'active', updated_at = now()
WHERE invite_token_hash = $1 AND status = 'invited' AND invite_expires_at > now()
RETURNING *;

-- Replaces the invite token, so the old link stops working.
-- name: ReplaceInvite :one
UPDATE users SET invite_token_hash = $2, invite_expires_at = $3, updated_at = now()
WHERE id = $1 AND status = 'invited'
RETURNING *;

-- name: GetUserByInvite :one
SELECT * FROM users WHERE invite_token_hash = $1;

-- name: TouchLastLogin :one
UPDATE users SET last_login_at = now(), updated_at = now() WHERE id = $1
RETURNING *;

-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, expires_at)
VALUES ($1, $2, $3);

-- name: GetSessionUser :one
SELECT users.*
FROM sessions
JOIN users ON users.id = sessions.user_id
WHERE sessions.token_hash = $1 AND sessions.expires_at > now() AND users.status = 'active';

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = $1;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = $1;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at <= now();
