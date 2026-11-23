# 12: Metadata Fields and Document Metadata

**What to build:** An Admin defines a Knowledge Base's Metadata Field schema, fills Metadata on Documents (one at a time or in bulk), and sees Documents that need metadata. Metadata appears in chat context and citations. Every Document also has read-only System Fields.

**Blocked by:** 04

**Status:** done

- [x] A Metadata Field has an immutable latin key (`^[a-z][a-z0-9_]*$`), a label that can change, a type (text, number, date, select, multi-select, boolean) and a required flag; select options have an immutable key and a changeable label
- [x] Keys cannot collide with System Field keys (title, filename, created_at, updated_at, external_id)
- [x] Metadata is validated against the schema with every error reported at once (required, unknown field, wrong type, invalid option, invalid date)
- [x] A Document missing required values gets status `needs_metadata` and is not indexed until they are filled
- [x] Adding a required field moves existing Documents to `needs_metadata`; deleting a field deletes its values; changing a field's type is refused
- [x] Metadata and schema changes update the Qdrant payload through a sync job without re-embedding (verified: no embedding calls on the fake server)
- [x] Admin can filter the Document list by status, Metadata and System Fields, and set one field's value on several selected Documents
- [x] The upload form shows the schema fields and applies them to every selected file
- [x] Chunk context sent to the chat Model and citations include the Document's Metadata

## Comments

- From 04: Qdrant payloads carry `kb_id`, `document_id`, `chunk_id` and `enabled`, and there are no payload indexes yet. Add indexes for the filterable fields here, or in 15.

**Built (12).**
- Schema: the `metadata_fields` table, `UNIQUE (kb_id, key)`, options as jsonb `[{key,label}]`, with a DB CHECK refusing System Field keys.
  - CRUD at `/api/knowledge-bases/{id}/metadata-fields[/{key}]`.
  - The key and type are immutable (422 `immutable`); labels and the required flag can change.
  - Options: their keys are immutable. Removing one in use is refused with `options.<optkey>` `in_use`.
- Metadata is one `documents.metadata` jsonb column with a GIN index, validated all at once:
  - codes `unknown_field`, `invalid_type`, `invalid_option`, `invalid_date` (year 1..9999), `too_long` (text up to 1000);
  - `PATCH /api/documents/{id}` is a merge patch, and null removes a value, including a required one (the Document then goes to needs_metadata).
- `needs_metadata`:
  - A schema change moves only `ready` Documents.
  - The index job decides ready or needs_metadata at start and finish under the schema lock, so a needs_metadata Document with Chunks always has its vectors.
  - A release goes to `ready` with no re-embedding, or to `queued` when there are no Chunks.
  - Audio waits after transcription.
- `sync_document_payload` (`payload` queue, one worker) writes the Qdrant `metadata` payload and a `held` flag (`status = needs_metadata`) with no embedding calls. Search excludes held points. It is enqueued in the same tx as every hold, release or Metadata change, and by the index job when Metadata changed mid-run.
- The list endpoint (ADR 0005's one hand-built query):
  - `filter=key:op:value` repeated, with operators by type, trimmed values, and numbers bound parsed;
  - `q` (ILIKE over title, filename and text values);
  - `tz` (IANA) for system date days;
  - keyset paging.
- Bulk: `PATCH /api/knowledge-bases/{id}/documents`, all-or-nothing, unknown ids → `document_ids.<i>` `not_found`.
- Upload: a `metadata` JSON part before `file`. After `file` it's 422, and so is trailing data. Raw text takes `metadata`.
- Chat: `RetrievedChunk.metadata` holds `[{key,label,type,value}]` with option labels, snapshotted. The prompt gets a `Label: value; …` line, with whitespace collapsed.
- UI:
  - the "Поля метаданных" tab: field editor, options, read-only System Fields;
  - the Document page's runtime Metadata form (zod schema from the field schema), with a needs_metadata prompt and a warning when clearing a required field;
  - the list: Metadata columns, the `q` search, a filter builder with chips, `tz`, row selection plus a bulk "Изменить поле" dialog, and a waiting banner;
  - a Metadata dialog before upload (a synchronous picker click) and fields in the text form;
  - a compact Metadata line on citations.

**Tests.**
- `knowledge/metadata_test.go`:
  - field rules;
  - all-at-once validation;
  - needs_metadata for raw text, upload and audio;
  - a required field holding back and releasing without re-embedding;
  - option in use;
  - a required field added mid-index ends with vectors;
  - Metadata changed mid-index reaches the payload;
  - a failure mid-index never leaves Chunks without vectors;
  - a metadata part after file;
  - filters, `q`, `tz`, bulk, year 0000, hex numbers, trailing JSON.
- `chat/metadata_test.go`: labelled context and citations; a held Document is not retrieved until filled; values stay on one line; held Documents don't crowd ready Chunks out.
- The UI was checked in headless Chrome against throwaway containers. A zod schema self-check script was run.
- EXPLAIN at 50k Documents:
  - selective containment: GIN with BitmapAnd, 0.8 ms;
  - a broad filter: pkey scan, 8.7 ms;
  - `q`: 5–7 ms.

**Deviations.**
- Payload indexes are left to ticket 15.
- No Document counts in the list API, so the banner doesn't count.
- Metadata is edited on the Document page, not in a slideover.
- A filter builder plus `q` replaces the mockup's single search box.
- Option removal in use is refused, not cascaded.
- A Document released to `ready` becomes searchable after its payload sync, about 1 s later.

**Nits to pick up later.**
- Payload sync ordering relies on one server process (a single-worker queue).
- No test for a transient Qdrant 503 mid-index.
- The broad-filter plan at scale is a pkey scan.
- The upload dialog and the banner weren't re-run in a browser after the last changes.
- `chat/Answer.vue` keeps an older `normal-case` override.
- ESLint didn't run in review (config error).
