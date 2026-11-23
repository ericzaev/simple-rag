-- name: CreateAPIKey :one
INSERT INTO api_keys (name, kb_id, app_id, secret_hash, mask)
VALUES (sqlc.arg(name), sqlc.narg(kb_id), sqlc.narg(app_id), sqlc.arg(secret_hash), sqlc.arg(mask))
RETURNING id, name, kb_id, app_id, mask, created_at, revoked_at;

-- The keys of one scope: pass its column, the other NULL.
-- name: ListAPIKeys :many
SELECT id, name, kb_id, app_id, mask, created_at, revoked_at FROM api_keys
WHERE kb_id = sqlc.narg(kb_id) OR app_id = sqlc.narg(app_id)
ORDER BY id;

-- name: ScopeExists :one
SELECT EXISTS (SELECT 1 FROM knowledge_bases k WHERE k.id = sqlc.narg(kb_id)::uuid
               UNION ALL
               SELECT 1 FROM apps a WHERE a.id = sqlc.narg(app_id)::uuid);

-- Revoking twice keeps the first time; no row only for an unknown key.
-- name: RevokeAPIKey :execrows
UPDATE api_keys SET revoked_at = coalesce(revoked_at, now()), updated_at = CASE WHEN revoked_at IS NULL THEN now() ELSE updated_at END
WHERE id = $1;

-- name: GetAPIKeyScope :one
SELECT kb_id, app_id FROM api_keys WHERE secret_hash = $1 AND revoked_at IS NULL;
