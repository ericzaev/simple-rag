-- +goose Up
ALTER TABLE apps ADD COLUMN published boolean NOT NULL DEFAULT false;

-- What the logs show of each answer: the retrieved Chunks as they were (a snapshot, since
-- Chunks change on re-index), the chat Model's usage when it reported one, timing, Feedback.
-- Timing is NULL for questions and for answers saved before it was recorded.
ALTER TABLE messages
    ADD COLUMN chunks            jsonb NOT NULL DEFAULT '[]',
    ADD COLUMN prompt_tokens     integer,
    ADD COLUMN completion_tokens integer,
    ADD COLUMN total_tokens      integer,
    ADD COLUMN retrieval_ms      integer,
    ADD COLUMN generation_ms     integer,
    ADD COLUMN feedback          text CHECK (feedback IN ('up', 'down')),
    ADD COLUMN updated_at        timestamptz NOT NULL DEFAULT now(),
    ADD CONSTRAINT messages_feedback_on_answers CHECK (role = 'answer' OR feedback IS NULL);

-- Messages are ordered by id, which is allocated when the turn starts (question before its
-- answer), so an answer saved late still sorts before the next question.
DROP INDEX messages_conversation_id_idx;
CREATE INDEX messages_conversation_id_id_idx ON messages (conversation_id, id);

-- Keyset pages by last activity: a User's Conversations with an App, and an App's logs.
DROP INDEX conversations_app_id_idx;
DROP INDEX conversations_user_id_idx;
CREATE INDEX conversations_app_id_updated_at_id_idx ON conversations (app_id, updated_at, id);
CREATE INDEX conversations_user_id_app_id_updated_at_id_idx ON conversations (user_id, app_id, updated_at, id);

-- +goose Down
DROP INDEX conversations_user_id_app_id_updated_at_id_idx;
DROP INDEX conversations_app_id_updated_at_id_idx;
CREATE INDEX conversations_user_id_idx ON conversations (user_id);
CREATE INDEX conversations_app_id_idx ON conversations (app_id);
DROP INDEX messages_conversation_id_id_idx;
CREATE INDEX messages_conversation_id_idx ON messages (conversation_id, created_at);
ALTER TABLE messages
    DROP CONSTRAINT messages_feedback_on_answers,
    DROP COLUMN updated_at,
    DROP COLUMN feedback,
    DROP COLUMN generation_ms,
    DROP COLUMN retrieval_ms,
    DROP COLUMN total_tokens,
    DROP COLUMN completion_tokens,
    DROP COLUMN prompt_tokens,
    DROP COLUMN chunks;
ALTER TABLE apps DROP COLUMN published;
