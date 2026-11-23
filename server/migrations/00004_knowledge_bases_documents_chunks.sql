-- +goose Up
CREATE TABLE knowledge_bases (
    id                 uuid PRIMARY KEY DEFAULT uuidv7(),
    name               text NOT NULL UNIQUE,
    description        text NOT NULL DEFAULT '',
    embedding_model_id uuid NOT NULL REFERENCES models (id) ON DELETE RESTRICT,
    -- Learned by embedding a probe text when the Knowledge Base is created.
    vector_size        integer NOT NULL CHECK (vector_size > 0),
    chunk_size         integer NOT NULL CHECK (chunk_size > 0),
    chunk_overlap      integer NOT NULL CHECK (chunk_overlap >= 0 AND chunk_overlap < chunk_size),
    separator          text NOT NULL CHECK (separator IN ('paragraph', 'line', 'sentence')),
    score_threshold    real NOT NULL CHECK (score_threshold BETWEEN 0 AND 1),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX knowledge_bases_embedding_model_id_idx ON knowledge_bases (embedding_model_id);

CREATE TABLE documents (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    kb_id        uuid NOT NULL REFERENCES knowledge_bases (id) ON DELETE CASCADE,
    title        text NOT NULL,
    text         text NOT NULL,
    -- sha256 of the raw text.
    content_hash bytea NOT NULL,
    status       text NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'indexing', 'ready', 'failed', 'needs_metadata', 'disabled')),
    error        text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT documents_failed_has_error CHECK ((status = 'failed') = (error IS NOT NULL))
);

CREATE INDEX documents_kb_id_id_idx ON documents (kb_id, id);

CREATE TABLE chunks (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    document_id uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    position    integer NOT NULL CHECK (position >= 0),
    text        text NOT NULL,
    -- sha256 of the normalized text, for collapsing identical Chunks in retrieval.
    text_hash   bytea NOT NULL,
    token_count integer NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    -- Re-indexing upserts by position, so a Chunk keeps its id (and its vector's id).
    UNIQUE (document_id, position)
);

-- +goose Down
DROP TABLE chunks;
DROP TABLE documents;
DROP TABLE knowledge_bases;
