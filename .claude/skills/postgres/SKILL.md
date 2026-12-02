---
name: postgres
description: Postgres conventions for this repo: schema, migrations, sqlc queries, transactions, Metadata jsonb, pagination. Load before writing a migration or a SQL query.
---

Postgres 18 through pgx/v5. Queries are generated with sqlc (ADR 0005) and migrations are run by goose on startup. This file covers how to write both.

## Migrations

- One goose SQL file per change in `server/migrations/`, named `NNNNN_<what>.sql`, with both `-- +goose Up` and `-- +goose Down`. Never edit a migration that has landed on `main`; add a new one.
- A migration must also apply cleanly to a database that already holds data. When adding a NOT NULL column, give it a default or backfill it in the same file.

## Schema conventions

- Primary key: `id uuid PRIMARY KEY DEFAULT uuidv7()`. Cursor pagination orders by `id`, because UUIDv7 sorts by time. Exception: `images` uses `(id, document_id)`, where `id` is derived from the image bytes so markers stay stable across re-index (ADR 0007).
- Every table has `created_at timestamptz NOT NULL DEFAULT now()`, and mutable tables also have `updated_at`, which the query sets (no triggers).
- Use `text` with `CHECK (status IN (…))` instead of Postgres enum types, so adding a value is a one-line migration. Document Status values are listed in `GLOSSARY.md`.
- Foreign keys use `ON DELETE CASCADE` where the parent owns the lifecycle (Knowledge Base → Document → Chunk/Image), and `RESTRICT` where deletion must be refused (a Model in use).
- Dedupe rules are written as partial unique indexes, which also catch races:
  - `UNIQUE (kb_id, content_hash) WHERE external_id IS NULL AND status <> 'failed'` (a failed Document never blocks a retry of the same file)
  - `UNIQUE (kb_id, external_id) WHERE external_id IS NOT NULL`
- Metadata is one `metadata jsonb NOT NULL DEFAULT '{}'` column with `GIN (metadata jsonb_path_ops)`. Go validates it against the Knowledge Base schema before the write. Postgres stores it and does not enforce the schema.
- Secrets are stored as `bytea` ciphertext (provider keys) or as a hash (API Keys, sessions), never in plaintext.

## Queries

- One `.sql` file per module in `server/queries/`, with named queries (`-- name: GetDocument :one`). Use `sqlc.arg` and `sqlc.narg` for optional filters that sqlc can express.
- The one exception is dynamic Document filters, built by hand on pgx (ADR 0005, Consequences): the Document list with arbitrary Metadata and System Field filters, and retrieval's System Field pre-filter, which reuse one condition builder (`documentFilter`). Field keys are always bind parameters (`(metadata->>$1)::date`).
- Merge-patch Metadata in a single statement: `metadata = jsonb_strip_nulls(metadata || $patch)`. Removing a field drops its key with `metadata - $key`.
- Upsert by External ID is `INSERT … ON CONFLICT (kb_id, external_id) WHERE external_id IS NOT NULL DO UPDATE …`, returning whether the row was inserted (`xmax = 0`) so the handler can choose 201 or 202.
- Paginate with a keyset (`WHERE id > $cursor ORDER BY id LIMIT $n+1`), never `OFFSET`.

## Transactions

- `pgx.BeginFunc(ctx, pool, func(tx) error { … })`. Inside it, call `queries.WithTx(tx)` and River's `InsertTx(ctx, tx, …)`, so the row change and its job commit together or not at all.
- Keep transactions short: no model calls, file I/O or Qdrant calls inside them. Those happen in jobs after the commit.

## Checking a query

Run `EXPLAIN (ANALYZE, BUFFERS)` on a seeded test database for any new query that filters `jsonb`, joins Chunks, or runs on the chat path. Mention the plan in your report if it isn't an index scan.
