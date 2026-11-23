-- +goose Up
-- The Admin's switches that take a Document, or one Chunk, out of answers without deleting it.
-- They are apart from status, which indexing owns: a ready Document that is not enabled is shown
-- as disabled, so 'disabled' is never stored in documents.status. A search hit counts only when
-- both are true, and the vector payload's enabled is their AND.
ALTER TABLE documents ADD COLUMN enabled boolean NOT NULL DEFAULT true;
ALTER TABLE chunks ADD COLUMN enabled boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE chunks DROP COLUMN enabled;
ALTER TABLE documents DROP COLUMN enabled;
