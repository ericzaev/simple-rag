-- +goose Up
-- Whether an App's answers end with Suggested Questions.
ALTER TABLE apps ADD COLUMN suggested_questions boolean NOT NULL DEFAULT false;

-- The Suggested Questions step of an answer (questions, failure, time in ns, usage); NULL when it
-- did not run.
ALTER TABLE messages
    ADD COLUMN suggestions jsonb,
    ADD CONSTRAINT messages_suggestions_on_answers CHECK (role = 'answer' OR suggestions IS NULL);

-- +goose Down
ALTER TABLE messages
    DROP CONSTRAINT messages_suggestions_on_answers,
    DROP COLUMN suggestions;
ALTER TABLE apps DROP COLUMN suggested_questions;
