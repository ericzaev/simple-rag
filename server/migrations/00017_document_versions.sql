-- +goose Up
-- The file, in the Document's folder, of its current version's upload. A new version's file gets
-- a name of its own, recorded with the version in one transaction, so a version never reads
-- another's bytes and two concurrent requests never share a file. NULL is the first upload's
-- file, "original".
ALTER TABLE documents ADD COLUMN original text;

-- +goose Down
ALTER TABLE documents DROP COLUMN original;
