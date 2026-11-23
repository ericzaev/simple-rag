-- +goose Up
-- A Knowledge Base's vectors are in the collection kb_<id>_v<collection_version>, behind the alias
-- kb_<id> (ADR 0004). While its embedding Model changes, reindex_model_id is the new one and the
-- collection reindex_version is built with it; on the switch the reindex columns become the current
-- ones. A failed change leaves reindex_model_id NULL and its reason in reindex_error.
-- reindex_version is the last version a re-index used, so a version is never built twice and
-- cleaning up after one re-index cannot drop the next one's collection.
ALTER TABLE knowledge_bases
    ADD COLUMN collection_version  integer NOT NULL DEFAULT 1,
    ADD COLUMN reindex_version     integer NOT NULL DEFAULT 1,
    ADD COLUMN reindex_model_id    uuid REFERENCES models (id) ON DELETE RESTRICT,
    ADD COLUMN reindex_vector_size integer CHECK (reindex_vector_size > 0),
    ADD COLUMN reindex_done        integer NOT NULL DEFAULT 0,
    ADD COLUMN reindex_total       integer NOT NULL DEFAULT 0,
    ADD COLUMN reindex_error       text,
    ADD CONSTRAINT knowledge_bases_reindex_model_has_size CHECK ((reindex_model_id IS NULL) = (reindex_vector_size IS NULL)),
    ADD CONSTRAINT knowledge_bases_reindex_runs_or_failed CHECK (reindex_model_id IS NULL OR reindex_error IS NULL),
    ADD CONSTRAINT knowledge_bases_reindex_version_latest CHECK (reindex_version >= collection_version);

-- +goose Down
ALTER TABLE knowledge_bases
    DROP COLUMN reindex_error,
    DROP COLUMN reindex_total,
    DROP COLUMN reindex_done,
    DROP COLUMN reindex_vector_size,
    DROP COLUMN reindex_model_id,
    DROP COLUMN reindex_version,
    DROP COLUMN collection_version;
