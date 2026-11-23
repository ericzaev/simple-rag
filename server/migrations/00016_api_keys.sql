-- +goose Up
-- An API Key lets an outside system use the public API within one scope. Only a sha256 of the
-- secret is kept (a random 130-bit secret needs no slow hash), plus a mask to tell keys apart.
-- Revoking sets revoked_at: the key stops working and stays listed. Each scope is its own
-- nullable column, exactly one set: an App scope adds app_id here and to the CHECK.
CREATE TABLE api_keys (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    name        text NOT NULL,
    kb_id       uuid REFERENCES knowledge_bases (id) ON DELETE CASCADE,
    secret_hash bytea NOT NULL UNIQUE,
    mask        text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    revoked_at  timestamptz,
    CONSTRAINT api_keys_one_scope CHECK (num_nonnulls(kb_id) = 1)
);

CREATE INDEX api_keys_kb_id_idx ON api_keys (kb_id);

-- +goose Down
DROP TABLE api_keys;
