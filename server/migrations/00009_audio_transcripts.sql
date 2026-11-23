-- +goose Up
-- The speech-to-text Model that turns audio uploaded to a Knowledge Base into a Transcript;
-- NULL when the Knowledge Base takes no audio.
ALTER TABLE knowledge_bases
    ADD COLUMN speech_to_text_model_id uuid REFERENCES models (id) ON DELETE RESTRICT;

CREATE INDEX knowledge_bases_speech_to_text_model_id_idx ON knowledge_bases (speech_to_text_model_id);

-- transcribing: an audio Document's transcribe_document job is running.
ALTER TABLE documents
    DROP CONSTRAINT documents_status_check,
    ADD CONSTRAINT documents_status_check
        CHECK (status IN ('queued', 'transcribing', 'indexing', 'ready', 'failed', 'needs_metadata', 'disabled'));

-- +goose Down
UPDATE documents SET status = 'failed', error = 'transcription was interrupted by a downgrade; upload the audio again'
WHERE status = 'transcribing';
ALTER TABLE documents
    DROP CONSTRAINT documents_status_check,
    ADD CONSTRAINT documents_status_check
        CHECK (status IN ('queued', 'indexing', 'ready', 'failed', 'needs_metadata', 'disabled'));

DROP INDEX knowledge_bases_speech_to_text_model_id_idx;
ALTER TABLE knowledge_bases DROP COLUMN speech_to_text_model_id;
