-- +goose Up
-- Voice input: the speech-to-text Model that turns a recorded question into text; NULL when
-- the App takes typed questions only.
ALTER TABLE apps
    ADD COLUMN speech_to_text_model_id uuid REFERENCES models (id) ON DELETE RESTRICT;

CREATE INDEX apps_speech_to_text_model_id_idx ON apps (speech_to_text_model_id);

-- +goose Down
DROP INDEX apps_speech_to_text_model_id_idx;
ALTER TABLE apps DROP COLUMN speech_to_text_model_id;
