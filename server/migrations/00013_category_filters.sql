-- +goose Up
-- A Category's static Metadata filter: [{field, op, value}], all of which must hold. Checked in Go
-- against the schemas of the Category's Knowledge Bases on every App update.
ALTER TABLE categories ADD COLUMN filter jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE categories DROP COLUMN filter;
