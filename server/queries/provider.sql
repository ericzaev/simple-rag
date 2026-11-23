-- name: ListProviders :many
SELECT p.id, p.name, p.base_url, p.api_key_mask, p.created_at,
       (SELECT count(*) FROM models m WHERE m.provider_id = p.id) AS model_count
FROM model_providers p
ORDER BY p.id;

-- name: GetProvider :one
SELECT * FROM model_providers WHERE id = $1;

-- name: GetProviderByName :one
SELECT * FROM model_providers WHERE name = $1;

-- name: CountProviderModels :one
SELECT count(*) FROM models WHERE provider_id = $1;

-- name: CreateProvider :one
INSERT INTO model_providers (id, name, base_url, api_key, api_key_mask)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (name) DO NOTHING
RETURNING *;

-- Leaves the key alone unless set_key is true.
-- name: UpdateProvider :one
UPDATE model_providers SET
    name = sqlc.arg(name),
    base_url = sqlc.arg(base_url),
    api_key = CASE WHEN sqlc.arg(set_key)::boolean THEN sqlc.narg(api_key)::bytea ELSE api_key END,
    api_key_mask = CASE WHEN sqlc.arg(set_key)::boolean THEN sqlc.narg(api_key_mask)::text ELSE api_key_mask END,
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteProvider :execrows
DELETE FROM model_providers WHERE id = $1;

-- name: LockProvidersForRotation :exec
LOCK TABLE model_providers IN SHARE ROW EXCLUSIVE MODE;

-- name: ListProviderKeysForUpdate :many
SELECT id, api_key FROM model_providers WHERE api_key IS NOT NULL ORDER BY id FOR UPDATE;

-- name: SetProviderKey :exec
UPDATE model_providers SET api_key = $2, updated_at = now() WHERE id = $1;

-- name: ListModels :many
SELECT * FROM models WHERE provider_id = $1 ORDER BY id;

-- name: ListModelIDs :many
SELECT id FROM models WHERE provider_id = $1;

-- name: GetModel :one
SELECT * FROM models WHERE id = $1;

-- name: GetModelByName :one
SELECT * FROM models WHERE provider_id = $1 AND name = $2;

-- name: CreateModel :one
INSERT INTO models (provider_id, name, type, structured_output, stream_usage, max_input_tokens, max_file_size_bytes)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (provider_id, name) DO NOTHING
RETURNING *;

-- name: UpdateModel :one
UPDATE models SET
    name = $2, structured_output = $3, stream_usage = $4, max_input_tokens = $5, max_file_size_bytes = $6,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: DeleteModel :execrows
DELETE FROM models WHERE id = $1;

-- Everything that uses one of the given Models, which blocks deleting it. Each table that
-- gets a RESTRICT foreign key to models adds an arm with UNION ALL.
-- name: ListModelUsages :many
SELECT u.model_id::uuid AS model_id, u.kind::text AS kind, u.id::uuid AS id, u.name::text AS name
FROM (
    SELECT embedding_model_id AS model_id, 'knowledge_base' AS kind, id, name FROM knowledge_bases
    UNION ALL
    SELECT speech_to_text_model_id, 'knowledge_base', id, name FROM knowledge_bases WHERE speech_to_text_model_id IS NOT NULL
    UNION ALL
    SELECT reindex_model_id, 'knowledge_base', id, name FROM knowledge_bases WHERE reindex_model_id IS NOT NULL
    UNION ALL
    SELECT chat_model_id, 'app', id, name FROM apps
    UNION ALL
    SELECT speech_to_text_model_id, 'app', id, name FROM apps WHERE speech_to_text_model_id IS NOT NULL
    UNION ALL
    SELECT classification_model_id, 'app', id, name FROM apps WHERE classification_model_id IS NOT NULL
) AS u
WHERE u.model_id = ANY (sqlc.arg(model_ids)::uuid[])
ORDER BY u.kind, u.name;

-- Every Model of every provider, for pickers; type filters when set.
-- name: ListAllModels :many
SELECT * FROM models
WHERE sqlc.narg(type)::text IS NULL OR type = sqlc.narg(type)::text
ORDER BY id;

-- name: GetModelWithProvider :one
SELECT sqlc.embed(m), p.base_url, p.api_key
FROM models m JOIN model_providers p ON p.id = m.provider_id
WHERE m.id = $1;
