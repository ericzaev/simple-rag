-- +goose Up
CREATE TABLE apps (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    name            text NOT NULL UNIQUE,
    description     text NOT NULL DEFAULT '',
    system_prompt   text NOT NULL DEFAULT '',
    chat_model_id   uuid NOT NULL REFERENCES models (id) ON DELETE RESTRICT,
    temperature     real NOT NULL CHECK (temperature BETWEEN 0 AND 2),
    max_tokens      integer NOT NULL CHECK (max_tokens > 0),
    history_window  integer NOT NULL CHECK (history_window >= 0),
    top_k           integer NOT NULL CHECK (top_k > 0),
    not_found_reply text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX apps_chat_model_id_idx ON apps (chat_model_id);

-- The Knowledge Bases an App answers from.
CREATE TABLE app_knowledge_bases (
    app_id     uuid NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    kb_id      uuid NOT NULL REFERENCES knowledge_bases (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, kb_id)
);

CREATE INDEX app_knowledge_bases_kb_id_idx ON app_knowledge_bases (kb_id);

CREATE TABLE conversations (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    app_id     uuid NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- An Admin's Preview test, kept out of the logs.
    preview    boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX conversations_app_id_idx ON conversations (app_id);
CREATE INDEX conversations_user_id_idx ON conversations (user_id);

CREATE TABLE messages (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    conversation_id uuid NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    role            text NOT NULL CHECK (role IN ('question', 'answer')),
    content         text NOT NULL,
    -- The answer stopped early (client left, or the model failed mid-stream); content is partial.
    interrupted     boolean NOT NULL DEFAULT false,
    -- Nothing passed the threshold: content is the App's not_found_reply, given without a chat call.
    no_context      boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT messages_flags_on_answers CHECK (role = 'answer' OR NOT (interrupted OR no_context))
);

CREATE INDEX messages_conversation_id_idx ON messages (conversation_id, created_at);

-- +goose Down
DROP TABLE messages;
DROP TABLE conversations;
DROP TABLE app_knowledge_bases;
DROP TABLE apps;
