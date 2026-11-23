-- name: CreateConversation :one
INSERT INTO conversations (app_id, user_id, preview) VALUES ($1, $2, $3) RETURNING id;

-- name: CreateMessage :exec
INSERT INTO messages (id, conversation_id, role, content, interrupted, no_context)
VALUES (sqlc.arg(id), sqlc.arg(conversation_id), sqlc.arg(role), sqlc.arg(content), sqlc.arg(interrupted), sqlc.arg(no_context));

-- name: GetConversation :one
SELECT id, app_id, preview, created_at FROM conversations WHERE id = $1 AND user_id = $2;

-- name: ListMessages :many
SELECT id, role, content, interrupted, no_context, created_at FROM messages
WHERE conversation_id = $1
ORDER BY created_at, id;
