-- +goose Up
-- Classification: the chat Model that classifies (NULL: the App's chat Model does), and what a
-- question that fits no Category gets (NULL: search all the App's Knowledge Bases; text: that reply).
ALTER TABLE apps
    ADD COLUMN classification_model_id uuid REFERENCES models (id) ON DELETE RESTRICT,
    ADD COLUMN no_category_reply       text;

CREATE INDEX apps_classification_model_id_idx ON apps (classification_model_id);

-- An App's Categories, replaced whole on every App update.
CREATE TABLE categories (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    app_id      uuid NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    position    integer NOT NULL,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, app_id)
);

-- Names are unique ignoring case: Classification picks a Category by name.
CREATE UNIQUE INDEX categories_app_id_lower_name_idx ON categories (app_id, lower(name));

-- A Category's Knowledge Bases are always some of its App's: detaching a Knowledge Base from the
-- App (or deleting it) removes it from the App's Categories too.
CREATE TABLE category_knowledge_bases (
    category_id uuid NOT NULL,
    app_id      uuid NOT NULL,
    kb_id       uuid NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (category_id, kb_id),
    FOREIGN KEY (category_id, app_id) REFERENCES categories (id, app_id) ON DELETE CASCADE,
    FOREIGN KEY (app_id, kb_id) REFERENCES app_knowledge_bases (app_id, kb_id) ON DELETE CASCADE
);

CREATE INDEX category_knowledge_bases_app_id_kb_id_idx ON category_knowledge_bases (app_id, kb_id);

-- How an answer's question was classified (Category, Standalone Question, failure, timing, usage);
-- NULL when Classification did not run.
ALTER TABLE messages
    ADD COLUMN classification jsonb,
    ADD CONSTRAINT messages_classification_on_answers CHECK (role = 'answer' OR classification IS NULL);

-- +goose Down
ALTER TABLE messages
    DROP CONSTRAINT messages_classification_on_answers,
    DROP COLUMN classification;
DROP TABLE category_knowledge_bases;
DROP TABLE categories;
DROP INDEX apps_classification_model_id_idx;
ALTER TABLE apps
    DROP COLUMN no_category_reply,
    DROP COLUMN classification_model_id;
