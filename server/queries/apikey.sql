-- name: CreateAPIKey :one
INSERT INTO api_keys (name, kb_id, secret_hash, mask) VALUES ($1, $2, $3, $4)
RETURNING id, name, kb_id, mask, created_at, revoked_at;

-- name: ListKnowledgeBaseAPIKeys :many
SELECT id, name, kb_id, mask, created_at, revoked_at FROM api_keys WHERE kb_id = $1 ORDER BY id;

-- name: KnowledgeBaseExists :one
SELECT EXISTS (SELECT 1 FROM knowledge_bases WHERE id = $1);

-- Revoking twice keeps the first time; no row only for an unknown key.
-- name: RevokeAPIKey :execrows
UPDATE api_keys SET revoked_at = coalesce(revoked_at, now()), updated_at = CASE WHEN revoked_at IS NULL THEN now() ELSE updated_at END
WHERE id = $1;

-- name: GetAPIKeyScope :one
SELECT kb_id FROM api_keys WHERE secret_hash = $1 AND revoked_at IS NULL;
