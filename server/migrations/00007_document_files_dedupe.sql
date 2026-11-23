-- +goose Up
-- content_hash is now the sha256 of the uploaded file's bytes, or of the raw text for a
-- text Document. A Document is unique on it within its Knowledge Base unless it has an
-- External ID (set through the public API, a later ticket), which is unique on its own,
-- or it failed, so the Admin can upload the same file again.
ALTER TABLE documents
    ADD COLUMN external_id text,
    -- The uploaded original, stored on the files volume; both NULL for a raw-text Document.
    ADD COLUMN file_name text,
    ADD COLUMN file_size bigint,
    ADD CONSTRAINT documents_file_has_size CHECK ((file_name IS NULL) = (file_size IS NULL));

-- Identical raw texts added before dedupe existed: keep the oldest non-failed one of each,
-- leaving failed ones alone as the index below does.
DELETE FROM documents d
USING documents o
WHERE o.kb_id = d.kb_id AND o.content_hash = d.content_hash AND o.id < d.id
  AND o.status <> 'failed' AND d.status <> 'failed';

CREATE UNIQUE INDEX documents_kb_id_content_hash_key ON documents (kb_id, content_hash)
    WHERE external_id IS NULL AND status <> 'failed';
CREATE UNIQUE INDEX documents_kb_id_external_id_key ON documents (kb_id, external_id) WHERE external_id IS NOT NULL;

-- +goose Down
DROP INDEX documents_kb_id_external_id_key;
DROP INDEX documents_kb_id_content_hash_key;
ALTER TABLE documents
    DROP CONSTRAINT documents_file_has_size,
    DROP COLUMN file_size,
    DROP COLUMN file_name,
    DROP COLUMN external_id;
