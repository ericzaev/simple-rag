-- name: ListApps :many
SELECT sqlc.embed(a),
       ARRAY(SELECT ak.kb_id FROM app_knowledge_bases ak WHERE ak.app_id = a.id ORDER BY ak.kb_id)::uuid[] AS knowledge_base_ids
FROM apps a
WHERE NOT sqlc.arg(published_only)::boolean OR a.published
ORDER BY a.id;

-- name: GetApp :one
SELECT sqlc.embed(a),
       ARRAY(SELECT ak.kb_id FROM app_knowledge_bases ak WHERE ak.app_id = a.id ORDER BY ak.kb_id)::uuid[] AS knowledge_base_ids
FROM apps a
WHERE a.id = $1;

-- name: GetAppByName :one
SELECT id FROM apps WHERE name = $1;

-- name: CreateApp :one
INSERT INTO apps (name, description, system_prompt, chat_model_id, temperature, max_tokens, history_window, top_k, not_found_reply, speech_to_text_model_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (name) DO NOTHING
RETURNING id;

-- name: UpdateApp :execrows
UPDATE apps SET
    name = $2, description = $3, system_prompt = $4, chat_model_id = $5, temperature = $6,
    max_tokens = $7, history_window = $8, top_k = $9, not_found_reply = $10, speech_to_text_model_id = $11,
    updated_at = now()
WHERE id = $1;

-- name: ListExistingKnowledgeBaseIDs :many
SELECT id FROM knowledge_bases WHERE id = ANY (sqlc.arg(ids)::uuid[]);

-- Replaces the App's Knowledge Bases with ids.
-- name: SetAppKnowledgeBases :exec
WITH gone AS (
    DELETE FROM app_knowledge_bases WHERE app_id = sqlc.arg(app_id) AND kb_id <> ALL (sqlc.arg(ids)::uuid[])
)
INSERT INTO app_knowledge_bases (app_id, kb_id)
SELECT sqlc.arg(app_id), unnest(sqlc.arg(ids)::uuid[])
ON CONFLICT DO NOTHING;

-- name: SetAppPublished :execrows
UPDATE apps SET published = $2, updated_at = now() WHERE id = $1;
