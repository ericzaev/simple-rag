-- +goose Up
-- Images extracted from Documents (ADR 0007). The file is on the files volume at
-- kb/<kb_id>/docs/<document_id>/images/<id>; this row holds its metadata. The id is derived
-- from the bytes, so an image keeps its id, and its marker in the Chunk text, across
-- re-indexing. The same image in two Documents is one id with a row (and a file) for each,
-- hence the composite key; it also serves lookups by id.
CREATE TABLE images (
    id          uuid NOT NULL,
    document_id uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    mime        text NOT NULL CHECK (mime IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/bmp')),
    size        bigint NOT NULL CHECK (size > 0),
    sha256      bytea NOT NULL,
    -- NULL when the format's size is not read (webp, bmp).
    width       integer CHECK (width > 0),
    height      integer CHECK (height > 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, document_id)
);

CREATE INDEX images_document_id_idx ON images (document_id);

-- +goose Down
DROP TABLE images;
