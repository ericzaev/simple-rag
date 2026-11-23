-- +goose Up
-- An API Key may be scoped to an App instead of a Knowledge Base: still exactly one scope.
ALTER TABLE api_keys
    ADD COLUMN app_id uuid REFERENCES apps (id) ON DELETE CASCADE,
    DROP CONSTRAINT api_keys_one_scope,
    ADD CONSTRAINT api_keys_one_scope CHECK (num_nonnulls(kb_id, app_id) = 1);

CREATE INDEX api_keys_app_id_idx ON api_keys (app_id);

-- A Conversation belongs to a User (the built-in chat) or to an End User of the App's API: the
-- caller's own identifier for a person, which names them within that App only. Exactly one is
-- set, and only Users have Previews.
ALTER TABLE conversations
    ALTER COLUMN user_id DROP NOT NULL,
    ADD COLUMN end_user text,
    ADD CONSTRAINT conversations_one_owner CHECK (num_nonnulls(user_id, end_user) = 1 AND (end_user IS NULL OR NOT preview));

CREATE INDEX conversations_end_user_app_id_updated_at_id_idx ON conversations (end_user, app_id, updated_at, id)
    WHERE end_user IS NOT NULL;

-- The Metadata filter an API caller sent with the question, for the answer's trace in the logs.
ALTER TABLE messages ADD COLUMN api_filters jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE messages DROP COLUMN api_filters;
DELETE FROM conversations WHERE end_user IS NOT NULL;
DROP INDEX conversations_end_user_app_id_updated_at_id_idx;
ALTER TABLE conversations
    DROP CONSTRAINT conversations_one_owner,
    DROP COLUMN end_user,
    ALTER COLUMN user_id SET NOT NULL;
DELETE FROM api_keys WHERE app_id IS NOT NULL;
DROP INDEX api_keys_app_id_idx;
ALTER TABLE api_keys
    DROP CONSTRAINT api_keys_one_scope,
    DROP COLUMN app_id,
    ADD CONSTRAINT api_keys_one_scope CHECK (num_nonnulls(kb_id) = 1);
