-- +goose Up
-- A Knowledge Base's Metadata Field schema. The key is immutable and never a System Field key;
-- options ([{key, label}], select and multi_select only) keep their keys, while labels change.
CREATE TABLE metadata_fields (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    kb_id      uuid NOT NULL REFERENCES knowledge_bases (id) ON DELETE CASCADE,
    key        text NOT NULL
        CHECK (key ~ '^[a-z][a-z0-9_]*$' AND key NOT IN ('title', 'filename', 'created_at', 'updated_at', 'external_id')),
    label      text NOT NULL,
    type       text NOT NULL CHECK (type IN ('text', 'number', 'date', 'select', 'multi_select', 'boolean')),
    required   boolean NOT NULL DEFAULT false,
    options    jsonb NOT NULL DEFAULT '[]',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kb_id, key)
);

-- A Document's values by field key, checked against the schema in Go before every write.
ALTER TABLE documents ADD COLUMN metadata jsonb NOT NULL DEFAULT '{}';
CREATE INDEX documents_metadata_idx ON documents USING gin (metadata jsonb_path_ops);

-- +goose Down
DROP INDEX documents_metadata_idx;
ALTER TABLE documents DROP COLUMN metadata;
DROP TABLE metadata_fields;
