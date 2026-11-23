-- name: ListKnowledgeBases :many
SELECT sqlc.embed(kb), m.max_input_tokens,
       (SELECT count(*) FROM documents d WHERE d.kb_id = kb.id) AS document_count
FROM knowledge_bases kb JOIN models m ON m.id = kb.embedding_model_id
ORDER BY kb.id;

-- name: GetKnowledgeBase :one
SELECT sqlc.embed(kb), m.max_input_tokens,
       (SELECT count(*) FROM documents d WHERE d.kb_id = kb.id) AS document_count
FROM knowledge_bases kb JOIN models m ON m.id = kb.embedding_model_id
WHERE kb.id = $1;

-- name: GetKnowledgeBaseByName :one
SELECT id FROM knowledge_bases WHERE name = $1;

-- name: CreateKnowledgeBase :one
INSERT INTO knowledge_bases (id, name, description, embedding_model_id, vector_size, chunk_size, chunk_overlap, separator, score_threshold, speech_to_text_model_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (name) DO NOTHING
RETURNING id;

-- name: UpdateKnowledgeBase :execrows
UPDATE knowledge_bases SET
    name = $2, description = $3, chunk_size = $4, chunk_overlap = $5, separator = $6, score_threshold = $7,
    speech_to_text_model_id = $8, updated_at = now()
WHERE id = $1;

-- name: DeleteKnowledgeBase :execrows
DELETE FROM knowledge_bases WHERE id = $1;

-- name: ListDocuments :many
SELECT d.id, d.kb_id, d.title, d.content_hash, d.file_name, d.file_size, d.status, d.error, d.created_at, d.updated_at,
       (SELECT count(*) FROM chunks c WHERE c.document_id = d.id) AS chunk_count
FROM documents d
WHERE d.kb_id = sqlc.arg(kb_id)
  AND (sqlc.narg(status)::text IS NULL OR d.status = sqlc.narg(status)::text)
  AND (sqlc.narg(cursor)::uuid IS NULL OR d.id > sqlc.narg(cursor)::uuid)
ORDER BY d.id
LIMIT sqlc.arg(lim);

-- name: GetDocument :one
SELECT d.id, d.kb_id, d.title, d.content_hash, d.file_name, d.file_size, d.status, d.error, d.created_at, d.updated_at,
       (SELECT count(*) FROM chunks c WHERE c.document_id = d.id) AS chunk_count
FROM documents d
WHERE d.id = $1;

-- No row when a Document without External ID, and not failed, has the same content_hash in the Knowledge Base.
-- name: CreateDocument :one
INSERT INTO documents (id, kb_id, title, text, content_hash, file_name, file_size)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (kb_id, content_hash) WHERE external_id IS NULL AND status <> 'failed' DO NOTHING
RETURNING id;

-- name: GetDocumentByContentHash :one
SELECT id FROM documents WHERE kb_id = $1 AND content_hash = $2 AND external_id IS NULL AND status <> 'failed';

-- name: SetDocumentText :exec
UPDATE documents SET text = $2, updated_at = now() WHERE id = $1;

-- Everything the index job needs, or no row when the Document is gone.
-- name: StartIndexing :one
UPDATE documents d SET status = 'indexing', error = NULL, updated_at = now()
FROM knowledge_bases kb
WHERE d.id = $1 AND kb.id = d.kb_id
RETURNING d.text, d.kb_id, d.file_name, kb.embedding_model_id, kb.chunk_size, kb.chunk_overlap, kb.separator;

-- What the transcribe job needs, or no row when the Document is gone or has its Transcript
-- (never empty) already: a re-run or rescue of a job that finished must not transcribe it
-- again, even while the Document waits, queued, for its index job.
-- name: StartTranscribing :one
UPDATE documents d SET status = 'transcribing', error = NULL, updated_at = now()
FROM knowledge_bases kb
WHERE d.id = $1 AND kb.id = d.kb_id AND d.status IN ('queued', 'transcribing') AND d.text = ''
RETURNING d.kb_id, d.file_name, kb.speech_to_text_model_id;

-- The Transcript becomes the Document's text, which waits for the index job.
-- name: SetTranscript :execrows
UPDATE documents SET text = $2, status = 'queued', updated_at = now() WHERE id = $1;

-- name: FinishIndexing :exec
UPDATE documents SET status = sqlc.arg(status), error = sqlc.narg(error), updated_at = now()
WHERE id = sqlc.arg(id);

-- Re-indexing keeps each position's id, so its vector is overwritten rather than duplicated.
-- name: UpsertChunks :many
INSERT INTO chunks (document_id, position, text, text_hash, token_count)
-- Set-returning functions in one SELECT list advance together, zipping the arrays.
SELECT sqlc.arg(document_id)::uuid, unnest(sqlc.arg(positions)::int[]), unnest(sqlc.arg(texts)::text[]),
       unnest(sqlc.arg(text_hashes)::bytea[]), unnest(sqlc.arg(token_counts)::int[])
ON CONFLICT (document_id, position) DO UPDATE SET
    text = excluded.text, text_hash = excluded.text_hash, token_count = excluded.token_count, updated_at = now()
RETURNING id, position;

-- name: DeleteChunksFrom :exec
DELETE FROM chunks WHERE document_id = $1 AND position >= $2;

-- name: ListChunks :many
SELECT id, position, text, text_hash, token_count FROM chunks
WHERE document_id = sqlc.arg(document_id)
  AND (sqlc.narg(cursor)::int IS NULL OR position > sqlc.narg(cursor)::int)
ORDER BY position
LIMIT sqlc.arg(lim);

-- name: ListSearchSettings :many
SELECT id, embedding_model_id, score_threshold FROM knowledge_bases
WHERE id = ANY (sqlc.arg(ids)::uuid[])
ORDER BY id;

-- The given Chunks that still exist and belong to a ready Document: a search hit whose
-- Chunk was deleted, or whose Document is not ready, is dropped. image_ids are the Document's
-- Images named in the text: a marker-shaped string without one is not an Image of the Chunk.
-- name: ListReadyChunks :many
SELECT c.id, c.text, c.document_id, d.title AS document_title, d.kb_id,
       ARRAY(SELECT i.id FROM images i WHERE i.document_id = c.document_id AND strpos(c.text, i.id::text) > 0)::uuid[] AS image_ids
FROM chunks c JOIN documents d ON d.id = c.document_id
WHERE c.id = ANY (sqlc.arg(ids)::uuid[]) AND d.status = 'ready';

-- A re-index keeps the rows of unchanged Images and drops those no longer in the text.
-- name: SetDocumentImages :exec
WITH gone AS (
    DELETE FROM images WHERE document_id = sqlc.arg(document_id) AND id <> ALL (sqlc.arg(ids)::uuid[])
)
INSERT INTO images (id, document_id, mime, size, sha256, width, height)
SELECT unnest(sqlc.arg(ids)::uuid[]), sqlc.arg(document_id)::uuid, unnest(sqlc.arg(mimes)::text[]),
       unnest(sqlc.arg(sizes)::bigint[]), unnest(sqlc.arg(sha256s)::bytea[]),
       nullif(unnest(sqlc.arg(widths)::int[]), 0), nullif(unnest(sqlc.arg(heights)::int[]), 0)
ON CONFLICT (id, document_id) DO NOTHING;

-- An Image of a ready Document in one of the given Knowledge Bases (any, when kb_ids is NULL),
-- with where its file is. The same image in several Documents: the oldest Document's copy.
-- name: GetImage :one
SELECT i.id, i.document_id, d.kb_id, i.mime, i.created_at
FROM images i JOIN documents d ON d.id = i.document_id
WHERE i.id = sqlc.arg(id) AND d.status = 'ready'
  AND (sqlc.narg(kb_ids)::uuid[] IS NULL OR d.kb_id = ANY (sqlc.narg(kb_ids)::uuid[]))
ORDER BY d.id
LIMIT 1;

-- name: DeleteDocumentImages :exec
DELETE FROM images WHERE document_id = $1;
