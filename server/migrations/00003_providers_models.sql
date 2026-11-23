-- +goose Up
CREATE TABLE model_providers (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    name         text NOT NULL UNIQUE,
    base_url     text NOT NULL,
    -- AES-GCM ciphertext with its nonce; the provider id is the additional data.
    api_key      bytea,
    -- What the API shows instead of the key, e.g. sk-…3f2a.
    api_key_mask text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT model_providers_key_has_mask CHECK ((api_key IS NULL) = (api_key_mask IS NULL))
);

-- Tables that use a Model reference it with ON DELETE RESTRICT, and add an arm to
-- ListModelUsages in queries/provider.sql.
CREATE TABLE models (
    id                  uuid PRIMARY KEY DEFAULT uuidv7(),
    provider_id         uuid NOT NULL REFERENCES model_providers (id) ON DELETE CASCADE,
    name                text NOT NULL,
    type                text NOT NULL CHECK (type IN ('chat', 'embedding', 'speech-to-text')),
    structured_output   boolean NOT NULL DEFAULT false,
    stream_usage        boolean NOT NULL DEFAULT false,
    max_input_tokens    integer CHECK (max_input_tokens > 0),
    max_file_size_bytes bigint CHECK (max_file_size_bytes > 0),
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider_id, name),
    CONSTRAINT models_chat_flags CHECK (type = 'chat' OR NOT (structured_output OR stream_usage)),
    CONSTRAINT models_embedding_tokens CHECK (type = 'embedding' OR max_input_tokens IS NULL),
    CONSTRAINT models_stt_file_size CHECK ((type = 'speech-to-text') = (max_file_size_bytes IS NOT NULL))
);

-- +goose Down
DROP TABLE models;
DROP TABLE model_providers;
