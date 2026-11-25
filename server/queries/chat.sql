-- The owner is a User (user_id) or an End User (end_user), the other NULL.
-- name: CreateConversation :one
INSERT INTO conversations (app_id, user_id, end_user, preview)
VALUES (sqlc.arg(app_id), sqlc.narg(user_id), sqlc.narg(end_user), sqlc.arg(preview)) RETURNING id;

-- A new question was asked in the Conversation: it moves to the top of the lists.
-- name: TouchConversation :exec
UPDATE conversations SET updated_at = now() WHERE id = $1;

-- name: CreateMessage :exec
INSERT INTO messages (id, conversation_id, role, content, interrupted, no_context,
                      chunks, prompt_tokens, completion_tokens, total_tokens, retrieval_ms, generation_ms, classification, api_filters)
VALUES (sqlc.arg(id), sqlc.arg(conversation_id), sqlc.arg(role), sqlc.arg(content), sqlc.arg(interrupted), sqlc.arg(no_context),
        sqlc.arg(chunks), sqlc.narg(prompt_tokens), sqlc.narg(completion_tokens), sqlc.narg(total_tokens),
        sqlc.narg(retrieval_ms), sqlc.narg(generation_ms), sqlc.narg(classification), coalesce(sqlc.narg(api_filters)::jsonb, '[]'));

-- One of a User's Conversations. Each owner kind has its own queries, so a prepared (generic)
-- plan keeps its index.
-- name: GetConversation :one
SELECT id, app_id, preview, created_at FROM conversations WHERE id = $1 AND user_id = $2;

-- One of an App's End User's Conversations.
-- name: GetEndUserConversation :one
SELECT id, app_id, preview, created_at FROM conversations WHERE id = $1 AND end_user = $2 AND app_id = $3;

-- Messages sort by id: allocated at turn start, question first, so a late-saved answer keeps its place.
-- name: ListMessages :many
SELECT id, role, content, interrupted, no_context, chunks, prompt_tokens, completion_tokens, total_tokens,
       retrieval_ms, generation_ms, classification, api_filters, suggestions, feedback, created_at
FROM messages
WHERE conversation_id = $1
ORDER BY id;

-- The last Messages, newest first, for the history sent to the chat Model.
-- name: ListRecentMessages :many
SELECT role, content FROM messages
WHERE conversation_id = $1
ORDER BY id DESC
LIMIT sqlc.arg(lim);

-- A User's Conversations with an App, most recently active first; the cursor is the last row's
-- (updated_at, id).
-- name: ListUserConversations :many
SELECT c.id, c.app_id, c.created_at, c.updated_at,
       coalesce((SELECT m.content FROM messages m WHERE m.conversation_id = c.id AND m.role = 'question'
                 ORDER BY m.id LIMIT 1), '')::text AS first_question
FROM conversations c
WHERE c.user_id = sqlc.arg(user_id) AND c.app_id = sqlc.arg(app_id) AND NOT c.preview
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (c.updated_at, c.id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY c.updated_at DESC, c.id DESC
LIMIT sqlc.arg(lim);

-- ListUserConversations for an App's End User (never a Preview).
-- name: ListEndUserConversations :many
SELECT c.id, c.app_id, c.created_at, c.updated_at,
       coalesce((SELECT m.content FROM messages m WHERE m.conversation_id = c.id AND m.role = 'question'
                 ORDER BY m.id LIMIT 1), '')::text AS first_question
FROM conversations c
WHERE c.end_user = sqlc.arg(end_user) AND c.app_id = sqlc.arg(app_id)
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (c.updated_at, c.id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY c.updated_at DESC, c.id DESC
LIMIT sqlc.arg(lim);

-- The App of an answer Message in one of the User's own non-Preview Conversations.
-- name: GetRateableAnswerApp :one
SELECT c.app_id FROM messages m
JOIN conversations c ON c.id = m.conversation_id
WHERE m.id = sqlc.arg(id) AND m.role = 'answer' AND c.user_id = sqlc.arg(user_id) AND NOT c.preview;

-- Whether the Message is an answer in one of the App's End User's Conversations.
-- name: IsEndUserAnswer :one
SELECT EXISTS (SELECT 1 FROM messages m
               JOIN conversations c ON c.id = m.conversation_id
               WHERE m.id = sqlc.arg(id) AND m.role = 'answer' AND c.end_user = sqlc.arg(end_user) AND c.app_id = sqlc.arg(app_id));

-- name: SetFeedback :exec
UPDATE messages SET feedback = sqlc.arg(feedback), updated_at = now() WHERE id = sqlc.arg(id);

-- An App's logs: every User's and End User's Conversations except Previews, most recently active first.
-- Tokens and time include Classification's and the Suggested Questions' (messages.classification and
-- messages.suggestions: usage, and time in ns).
-- name: ListAppLogs :many
SELECT c.id, c.user_id, u.email AS user_email, c.end_user, c.created_at, c.updated_at,
       coalesce((SELECT m.content FROM messages m WHERE m.conversation_id = c.id AND m.role = 'question'
                 ORDER BY m.id LIMIT 1), '')::text AS first_question,
       -- The Categories the answers were classified into, each once, in order of first use.
       ARRAY(SELECT k.category FROM (
                 SELECT DISTINCT ON (m.classification->>'category') m.classification->>'category' AS category, m.id
                 FROM messages m
                 WHERE m.conversation_id = c.id AND m.classification->>'category' IS NOT NULL
                 ORDER BY m.classification->>'category', m.id) k
             ORDER BY k.id)::text[] AS categories,
       s.message_count, s.feedback_up, s.feedback_down, s.no_context, s.no_category, s.retried_without_filters, s.total_tokens, s.timed_answers, s.total_ms
FROM conversations c
LEFT JOIN users u ON u.id = c.user_id
CROSS JOIN LATERAL (
    SELECT count(*)                                    AS message_count,
           count(*) FILTER (WHERE m.feedback = 'up')   AS feedback_up,
           count(*) FILTER (WHERE m.feedback = 'down') AS feedback_down,
           coalesce(bool_or(m.no_context), false)::boolean AS no_context,
           coalesce(bool_or((m.classification->>'fixed_reply')::boolean), false)::boolean AS no_category,
           coalesce(bool_or((m.classification->>'retried_without_filters')::boolean), false)::boolean AS retried_without_filters,
           coalesce(sum(coalesce(m.total_tokens, 0) + coalesce((m.classification->'usage'->>'total_tokens')::integer, 0)
                        + coalesce((m.suggestions->'usage'->>'total_tokens')::integer, 0)), 0)::bigint AS total_tokens,
           -- Answers with timing, and their total time; Go averages them.
           count(m.retrieval_ms + m.generation_ms)                         AS timed_answers,
           coalesce(sum(m.retrieval_ms + m.generation_ms + coalesce((m.classification->>'time')::bigint / 1000000, 0)
                        + coalesce((m.suggestions->>'time')::bigint / 1000000, 0)), 0)::bigint AS total_ms
    FROM messages m WHERE m.conversation_id = c.id
) s
WHERE c.app_id = sqlc.arg(app_id) AND NOT c.preview
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL OR (c.updated_at, c.id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY c.updated_at DESC, c.id DESC
LIMIT sqlc.arg(lim);

-- name: GetLogConversation :one
SELECT c.id, c.app_id, c.user_id, u.email AS user_email, c.end_user, c.created_at
FROM conversations c
LEFT JOIN users u ON u.id = c.user_id
WHERE c.id = $1 AND NOT c.preview;

-- The only writer of messages.suggestions: the step runs once its answer is saved and sent.
-- name: SetMessageSuggestions :exec
UPDATE messages SET suggestions = sqlc.arg(suggestions), updated_at = now() WHERE id = sqlc.arg(id) AND role = 'answer';
