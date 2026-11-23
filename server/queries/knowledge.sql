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

-- name: GetDocument :one
SELECT d.id, d.kb_id, d.title, d.content_hash, d.file_name, d.file_size, d.status, d.error, d.created_at, d.updated_at,
       d.external_id, d.metadata, d.enabled,
       (SELECT count(*) FROM chunks c WHERE c.document_id = d.id) AS chunk_count
FROM documents d
WHERE d.id = $1;

-- No row when the Knowledge Base has the External ID already or, for a Document without one, a
-- Document without one (and not failed) with the same content_hash: only those unique indexes
-- can apply to a new row, so the conflict is one of them.
-- name: CreateDocument :one
INSERT INTO documents (id, kb_id, title, text, content_hash, file_name, file_size, status, metadata, external_id, original)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT DO NOTHING
RETURNING id;

-- name: GetDocumentByContentHash :one
SELECT id FROM documents WHERE kb_id = $1 AND content_hash = $2 AND external_id IS NULL AND status <> 'failed';

-- name: GetDocumentByExternalID :one
SELECT id FROM documents WHERE kb_id = $1 AND external_id = $2;

-- A Document of the Knowledge Base, locked until a new version of it commits.
-- name: LockDocument :one
SELECT title, content_hash, status, metadata, file_name, external_id, original FROM documents
WHERE id = $1 AND kb_id = $2 FOR UPDATE;

-- A new version's content, queued for indexing (or transcription, with text '').
-- name: ReplaceDocumentContent :exec
UPDATE documents SET title = $2, text = $3, content_hash = $4, file_name = $5, file_size = $6, original = $7,
    status = 'queued', error = NULL, metadata = coalesce(sqlc.narg(metadata), metadata), updated_at = now()
WHERE id = $1;

-- name: RenameDocument :exec
UPDATE documents SET title = $2, file_name = $3, updated_at = now() WHERE id = $1;

-- The Document's current content, locked until the transaction ends. no_text: not extracted or
-- transcribed yet (or a raw text, which is never empty).
-- name: LockDocumentContent :one
SELECT content_hash, file_name, text = '' AS no_text FROM documents WHERE id = $1 FOR UPDATE;

-- Where the Document's uploaded file is: original names it in the Document's folder.
-- name: GetDocumentOriginal :one
SELECT kb_id, file_name, original FROM documents WHERE id = $1;

-- name: DeleteDocumentByExternalID :one
DELETE FROM documents WHERE kb_id = $1 AND external_id = $2 RETURNING id, kb_id;

-- name: SetDocumentText :exec
UPDATE documents SET text = $2, updated_at = now() WHERE id = $1;

-- Everything the index job needs, or no row when the Document is gone or waits for Metadata.
-- A Document lacking a required value and without Chunks is not indexed: it becomes
-- needs_metadata instead. One with Chunks (a retry, a re-index) is indexed, and FinishIndexed
-- decides, so its Chunks always end with their vectors.
-- name: StartIndexing :one
UPDATE documents d SET
    status = CASE WHEN d.metadata ?& ARRAY(SELECT f.key FROM metadata_fields f WHERE f.kb_id = d.kb_id AND f.required)
                       OR EXISTS (SELECT 1 FROM chunks c WHERE c.document_id = d.id)
                  THEN 'indexing' ELSE 'needs_metadata' END,
    error = NULL, updated_at = now()
FROM knowledge_bases kb
WHERE d.id = $1 AND kb.id = d.kb_id AND d.status <> 'needs_metadata'
RETURNING d.status, d.text, d.kb_id, d.file_name, d.original, d.content_hash, kb.embedding_model_id, kb.chunk_size, kb.chunk_overlap, kb.separator;

-- What the transcribe job needs, or no row when the Document is gone or has its Transcript
-- (never empty) already: a re-run or rescue of a job that finished must not transcribe it
-- again, even while the Document waits, queued, for its index job.
-- name: StartTranscribing :one
UPDATE documents d SET status = 'transcribing', error = NULL, updated_at = now()
FROM knowledge_bases kb
WHERE d.id = $1 AND kb.id = d.kb_id AND d.status IN ('queued', 'transcribing') AND d.text = ''
RETURNING d.kb_id, d.file_name, d.original, d.content_hash, kb.speech_to_text_model_id;

-- The Transcript becomes the Document's text, which waits for the index job; no row when the
-- Document is gone or its content was replaced since transcription started.
-- name: SetTranscript :execrows
UPDATE documents SET text = $2, status = 'queued', updated_at = now() WHERE id = $1 AND content_hash = $3;

-- No row when the Document is gone or its content is no longer content_hash (when given): a
-- job of a replaced version must not settle the new one.
-- name: FinishIndexing :execrows
UPDATE documents SET status = sqlc.arg(status), error = sqlc.narg(error), updated_at = now()
WHERE id = sqlc.arg(id) AND (sqlc.narg(content_hash)::bytea IS NULL OR content_hash = sqlc.narg(content_hash));

-- An indexed Document becomes ready, or needs_metadata when a required field was added while
-- it was indexed, and only while its content is still the one indexed. changed: its Metadata, or enabled, is no longer what its vectors were written with.
-- name: FinishIndexed :one
UPDATE documents d SET
    status = CASE WHEN d.metadata ?& ARRAY(SELECT f.key FROM metadata_fields f WHERE f.kb_id = d.kb_id AND f.required)
                  THEN 'ready' ELSE 'needs_metadata' END,
    error = NULL, updated_at = now()
WHERE d.id = sqlc.arg(id) AND d.status = 'indexing' AND d.content_hash = sqlc.arg(content_hash)
RETURNING d.status, (d.metadata <> sqlc.arg(indexed_metadata)::jsonb OR d.enabled <> sqlc.arg(indexed_enabled)::boolean)::boolean AS changed;

-- Re-indexing keeps each position's id, so its vector is overwritten rather than duplicated.
-- A Chunk the Admin disabled stays disabled only while its position keeps the same text.
-- name: UpsertChunks :many
INSERT INTO chunks (document_id, position, text, text_hash, token_count)
-- Set-returning functions in one SELECT list advance together, zipping the arrays.
SELECT sqlc.arg(document_id)::uuid, unnest(sqlc.arg(positions)::int[]), unnest(sqlc.arg(texts)::text[]),
       unnest(sqlc.arg(text_hashes)::bytea[]), unnest(sqlc.arg(token_counts)::int[])
ON CONFLICT (document_id, position) DO UPDATE SET
    text = excluded.text, text_hash = excluded.text_hash, token_count = excluded.token_count, updated_at = now(),
    enabled = chunks.enabled OR chunks.text_hash <> excluded.text_hash
RETURNING id, position, enabled;

-- name: DeleteChunksFrom :exec
DELETE FROM chunks WHERE document_id = $1 AND position >= $2;

-- name: ListChunks :many
SELECT id, position, text, text_hash, token_count, enabled FROM chunks
WHERE document_id = sqlc.arg(document_id)
  AND (sqlc.narg(cursor)::int IS NULL OR position > sqlc.narg(cursor)::int)
ORDER BY position
LIMIT sqlc.arg(lim);

-- In creation order: Retrieve breaks rank ties between Knowledge Bases by it.
-- name: ListSearchSettings :many
SELECT id, embedding_model_id, score_threshold FROM knowledge_bases
WHERE id = ANY (sqlc.arg(ids)::uuid[])
ORDER BY created_at, id;

-- The given enabled Chunks that still exist and belong to a ready, enabled Document: a search hit
-- whose Chunk was deleted or disabled, or whose Document is not ready or disabled, is dropped. This
-- is the only query that checks search hits against Postgres.
-- image_ids are the Document's Images named in the text: a marker-shaped string without one is
-- not an Image of the Chunk.
-- name: ListReadyChunks :many
SELECT c.id, c.text, c.text_hash, c.document_id, d.title AS document_title, d.kb_id, d.metadata,
       ARRAY(SELECT i.id FROM images i WHERE i.document_id = c.document_id AND strpos(c.text, i.id::text) > 0)::uuid[] AS image_ids
FROM chunks c JOIN documents d ON d.id = c.document_id
WHERE c.id = ANY (sqlc.arg(ids)::uuid[]) AND d.status = 'ready' AND d.enabled AND c.enabled;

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

-- name: ListMetadataFields :many
SELECT * FROM metadata_fields WHERE kb_id = ANY (sqlc.arg(kb_ids)::uuid[]) ORDER BY id;

-- Schema changes take the Knowledge Base row FOR UPDATE and Metadata writes FOR SHARE, so a
-- write is always checked against the schema it commits under.
-- name: LockKnowledgeBaseForSchemaChange :one
SELECT id FROM knowledge_bases WHERE id = $1 FOR UPDATE;

-- name: LockKnowledgeBaseForMetadata :one
SELECT id FROM knowledge_bases WHERE id = $1 FOR SHARE;

-- name: CreateMetadataField :one
INSERT INTO metadata_fields (kb_id, key, label, type, required, options)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (kb_id, key) DO NOTHING
RETURNING *;

-- name: UpdateMetadataField :one
UPDATE metadata_fields SET label = $3, required = $4, options = $5, updated_at = now()
WHERE kb_id = $1 AND key = $2
RETURNING *;

-- name: DeleteMetadataField :execrows
DELETE FROM metadata_fields WHERE kb_id = $1 AND key = $2;

-- How many of the Knowledge Base's Documents hold the value: {"key": "opt"} for select,
-- {"key": ["opt"]} for multi_select.
-- name: CountDocumentsWithMetadata :one
SELECT count(*) FROM documents WHERE kb_id = $1 AND metadata @> sqlc.arg(value)::jsonb;

-- The Documents a new required value holds back: ready ones lacking it stop being searchable,
-- keeping their Chunks and vectors. Documents still on their way are held back by their index job.
-- name: RequireMetadataValue :many
UPDATE documents SET status = 'needs_metadata', updated_at = now()
WHERE kb_id = $1 AND status = 'ready' AND NOT metadata ? sqlc.arg(key)::text
RETURNING id;

-- Removes a deleted field's values and returns the Documents whose payload must follow.
-- name: RemoveMetadataValue :many
UPDATE documents SET metadata = metadata - sqlc.arg(key)::text, updated_at = now()
WHERE kb_id = $1 AND metadata ? sqlc.arg(key)::text
RETURNING id;

-- Merge-patches the Metadata of the Knowledge Base's Documents among ids (null removes a value).
-- name: PatchMetadata :many
UPDATE documents SET metadata = jsonb_strip_nulls(metadata || sqlc.arg(patch)::jsonb), updated_at = now()
WHERE kb_id = $1 AND id = ANY (sqlc.arg(ids)::uuid[])
RETURNING id;

-- Releases the given needs_metadata Documents that now have every required value: one with
-- Chunks has its vectors and is ready at once, one without is queued for indexing.
-- name: ReleaseCompleteDocuments :many
UPDATE documents d SET
    status = CASE WHEN EXISTS (SELECT 1 FROM chunks c WHERE c.document_id = d.id) THEN 'ready' ELSE 'queued' END,
    updated_at = now()
WHERE d.kb_id = $1 AND d.id = ANY (sqlc.arg(ids)::uuid[]) AND d.status = 'needs_metadata'
  AND d.metadata ?& ARRAY(SELECT f.key FROM metadata_fields f WHERE f.kb_id = d.kb_id AND f.required)
RETURNING d.id, d.status;

-- ReleaseCompleteDocuments for every Document of the Knowledge Base, after a field stops being required.
-- name: ReleaseCompleteKnowledgeBase :many
UPDATE documents d SET
    status = CASE WHEN EXISTS (SELECT 1 FROM chunks c WHERE c.document_id = d.id) THEN 'ready' ELSE 'queued' END,
    updated_at = now()
WHERE d.kb_id = $1 AND d.status = 'needs_metadata'
  AND d.metadata ?& ARRAY(SELECT f.key FROM metadata_fields f WHERE f.kb_id = d.kb_id AND f.required)
RETURNING d.id, d.status;

-- Holds back the given ready Documents whose required value was removed, keeping their Chunks and vectors.
-- name: HoldIncompleteDocuments :exec
UPDATE documents d SET status = 'needs_metadata', updated_at = now()
WHERE d.kb_id = $1 AND d.id = ANY (sqlc.arg(ids)::uuid[]) AND d.status = 'ready'
  AND NOT d.metadata ?& ARRAY(SELECT f.key FROM metadata_fields f WHERE f.kb_id = d.kb_id AND f.required);

-- name: ListDocumentsByID :many
SELECT d.id, d.kb_id, d.title, d.content_hash, d.file_name, d.file_size, d.status, d.error, d.created_at, d.updated_at,
       d.external_id, d.metadata, d.enabled,
       (SELECT count(*) FROM chunks c WHERE c.document_id = d.id) AS chunk_count
FROM documents d
WHERE d.kb_id = $1 AND d.id = ANY (sqlc.arg(ids)::uuid[]);

-- What the payload sync needs, or no row when the Document is gone.
-- name: GetDocumentPayload :one
SELECT kb_id, status, metadata, enabled FROM documents WHERE id = $1;

-- name: ListDisabledChunkIDs :many
SELECT id FROM chunks WHERE document_id = $1 AND NOT enabled;

-- name: SetDocumentEnabled :execrows
UPDATE documents SET enabled = $2, updated_at = now() WHERE id = $1;

-- The Chunk's Document, locked against indexing (which updates its row) until the edit commits,
-- with what bounds an edited text; no row when the Chunk is not one of the Document's.
-- name: LockChunkDocument :one
SELECT d.status, kb.chunk_size, m.max_input_tokens
FROM chunks c JOIN documents d ON d.id = c.document_id
JOIN knowledge_bases kb ON kb.id = d.kb_id JOIN models m ON m.id = kb.embedding_model_id
WHERE c.id = sqlc.arg(chunk_id) AND c.document_id = sqlc.arg(document_id)
FOR SHARE OF d;

-- name: ListDocumentImageIDs :many
SELECT id FROM images WHERE document_id = $1;

-- A NULL argument leaves that column alone; text, text_hash and token_count change together.
-- name: UpdateChunk :one
UPDATE chunks SET
    text = coalesce(sqlc.narg(text), text),
    text_hash = coalesce(sqlc.narg(text_hash), text_hash),
    token_count = coalesce(sqlc.narg(token_count), token_count),
    enabled = coalesce(sqlc.narg(enabled), enabled),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING id, position, text, text_hash, token_count, enabled;

-- What re-embedding a Chunk needs, or no row when it is gone. enabled is the Chunk's AND its Document's.
-- name: GetChunkPayload :one
SELECT c.text, c.text_hash, c.document_id, (c.enabled AND d.enabled)::boolean AS enabled,
       d.kb_id, d.status, d.metadata, kb.embedding_model_id
FROM chunks c JOIN documents d ON d.id = c.document_id JOIN knowledge_bases kb ON kb.id = d.kb_id
WHERE c.id = $1;

-- kb_id NULL deletes the Document of any Knowledge Base.
-- name: DeleteDocument :one
DELETE FROM documents WHERE id = sqlc.arg(id) AND (sqlc.narg(kb_id)::uuid IS NULL OR kb_id = sqlc.narg(kb_id))
RETURNING id, kb_id;

-- The given ids that are Chunks, for the reconcile.
-- name: ListExistingChunkIDs :many
SELECT id FROM chunks WHERE id = ANY (sqlc.arg(ids)::uuid[]);

-- Every Metadata Field, for re-creating their payload indexes at startup.
-- name: ListAllMetadataFields :many
SELECT kb_id, key, type FROM metadata_fields ORDER BY id;

-- The Categories, of Apps searching the Knowledge Base, whose static filter contains condition
-- (a jsonb array such as [{"field": "signed_at"}]), each as its App's id and name.
-- name: ListCategoryFilterUsages :many
SELECT a.id AS app_id, a.name AS app_name, c.name AS category_name
FROM categories c
JOIN apps a ON a.id = c.app_id
WHERE c.filter @> sqlc.arg(condition)::jsonb
  AND EXISTS (SELECT 1 FROM category_knowledge_bases ck WHERE ck.category_id = c.id AND ck.kb_id = sqlc.arg(kb_id))
ORDER BY a.name, c.position;

-- LockKnowledgeBaseForMetadata for several Knowledge Bases, in id order.
-- name: LockKnowledgeBasesForMetadata :many
SELECT id FROM knowledge_bases WHERE id = ANY (sqlc.arg(ids)::uuid[]) ORDER BY id FOR SHARE;

-- Where the Knowledge Base's vectors are written: its collection, and reindex_version while a
-- re-index builds it with reindex_model_id.
-- name: GetCollections :one
SELECT collection_version, embedding_model_id, reindex_model_id, reindex_vector_size, reindex_version FROM knowledge_bases WHERE id = $1;

-- Takes the next collection version and returns it. No row when the Knowledge Base is gone or a re-index runs already.
-- name: StartReindex :one
UPDATE knowledge_bases SET
    reindex_model_id = sqlc.arg(model_id), reindex_vector_size = sqlc.arg(vector_size), reindex_version = reindex_version + 1,
    reindex_done = 0, reindex_total = 0, reindex_error = NULL, updated_at = now()
WHERE id = sqlc.arg(id) AND reindex_model_id IS NULL
RETURNING reindex_version;

-- name: SetReindexTotal :exec
UPDATE knowledge_bases SET reindex_done = 0, updated_at = now(),
    reindex_total = (SELECT count(*) FROM chunks c JOIN documents d ON d.id = c.document_id WHERE d.kb_id = $1)
WHERE id = $1;

-- name: AddReindexDone :exec
UPDATE knowledge_bases SET reindex_done = least(reindex_done + sqlc.arg(n)::int, reindex_total), updated_at = now()
WHERE id = sqlc.arg(id);

-- The Knowledge Base's Chunks after cursor in id order, or those among ids, with their payload.
-- enabled is the Chunk's AND its Document's.
-- name: ListChunksToCopy :many
SELECT c.id, c.document_id, c.text, c.text_hash, (c.enabled AND d.enabled)::boolean AS enabled, d.status, d.metadata
FROM chunks c JOIN documents d ON d.id = c.document_id
WHERE d.kb_id = sqlc.arg(kb_id) AND c.id > sqlc.arg(cursor)
  AND (sqlc.narg(ids)::uuid[] IS NULL OR c.id = ANY (sqlc.narg(ids)::uuid[]))
ORDER BY c.id
LIMIT sqlc.arg(lim);

-- Fails the re-index building version; 0 rows when it is not the one running (switched, failed already).
-- name: FailReindex :execrows
UPDATE knowledge_bases SET reindex_model_id = NULL, reindex_vector_size = NULL, reindex_error = sqlc.arg(reason), updated_at = now()
WHERE id = sqlc.arg(id) AND reindex_model_id IS NOT NULL AND reindex_version = sqlc.arg(version);

-- The collection version becomes the current one, with its Model; 0 rows when it is not the one running.
-- name: FinishReindex :execrows
UPDATE knowledge_bases SET
    embedding_model_id = reindex_model_id, vector_size = reindex_vector_size, collection_version = reindex_version,
    reindex_model_id = NULL, reindex_vector_size = NULL, updated_at = now()
WHERE id = sqlc.arg(id) AND reindex_model_id IS NOT NULL AND reindex_version = sqlc.arg(version);
