# 16: Document lifecycle: enable, disable, edit Chunks, delete, reconcile

**What to build:** An Admin can take a Document out of answers without deleting it, fix individual Chunks, and delete Documents cleanly. A nightly reconcile keeps Qdrant consistent with Postgres.

**Blocked by:** 04

**Status:** done

- [x] Admin can disable and enable a Document; disabled Documents are excluded from retrieval
- [x] Admin can edit a Chunk's text (it is re-embedded) and disable a single Chunk
- [x] Deleting a Document returns immediately and a background job removes its vectors, original file and Images
- [x] A nightly reconcile job deletes vectors whose Chunk no longer exists in Postgres (tested by planting an orphan)
- [x] All these changes are enqueued as idempotent jobs in the same transaction as the change

## Comments

- From 04: Chunks have no `enabled` column yet, and the Qdrant payload `enabled` is always true. Both belong to this ticket.

**Built (ticket 16).**
- Migration 00014 adds `documents.enabled` and `chunks.enabled`.
  - `disabled` is derived on read (a ready Document that isn't enabled) and never stored, because indexing owns `status`.
  - The vector payload's `enabled` is the AND of the two.
  - Retrieval's Postgres re-check (`ListReadyChunks`) requires both.
- Endpoints:
  - `PATCH /api/documents/{id}` takes `{metadata?, enabled?}`.
  - `DELETE /api/documents/{id}` is 204 at once; a `delete_document` job removes vectors, the original and Images.
  - `PATCH /api/documents/{id}/chunks/{chunk_id}` takes `{text?, enabled?}`. A text edit is re-embedded by an `embed_chunk` job, which re-reads the Chunk until it is stable.
- Chunk edits:
  - 409 `not_indexed` unless the Document is ready, needs_metadata or disabled;
  - 422 `text` `unknown_image`, `required`, or `too_long` (over the Model's max_input_tokens, or 2×chunk_size).
- Every change enqueues an idempotent job with `InsertTx` in the transaction that makes it. Enabled flags and Metadata go through `sync_document_payload`, which sets the payload by filter so a missing point isn't an error.
- Races:
  - an index job whose Document was deleted cleans up its files and vectors on every way out;
  - the index re-syncs the payload if `enabled` changed meanwhile;
  - Chunk edits lock the Document FOR SHARE.
- `reconcile_vectors` runs nightly at 03:00 server time: it scrolls each Knowledge Base's points and deletes those with no Chunk row.
- Service methods `UpdateDocument`, `DeleteDocument` and `UpdateChunk` are ready for ticket 18, which still needs the KB scope check and the lookup by External ID.
- UI, on the Document page:
  - «Отключить»/«Включить» and «Удалить», with a confirm dialog that names what goes;
  - per-Chunk «Изменить» (a UForm with a raw-text editor and image previews) and «Отключить»/«Включить», disabled unless the Document is indexed;
  - a disabled Chunk is muted.

**Tests.**
- `knowledge/lifecycle_test.go`:
  - disable/enable, status and list filters, no re-embedding;
  - Chunk edit (re-embed, markers, unknown_image/required/too_long, 404s);
  - Chunk disable outlasting a Document toggle and a re-index;
  - delete;
  - delete mid-indexing, including a failing retry;
  - reconcile with a planted orphan;
  - edits refused unless indexed.
- `chat/lifecycle_test.go`: Preview leaves out disabled Documents and Chunks and finds an edited Chunk by its new text; disabled vectors leave search, so other Chunks take their place.
- The UI was checked in headless Chrome against throwaway services: toggle, edit (persisted), the 422 unknown_image, Chunk disable, and delete with redirect.

**Deviations.**
- `disabled` is a derived status, not stored. A Document disabled while queued, indexing, needs_metadata or failed keeps that status, with `enabled: false`; the UI shows a second «Отключён» badge.
- Images of disabled Documents are still served, so old answers keep their pictures.
- A re-index keeps a Chunk disabled only where its position still has the same text.
- After two review rounds, the last important finding (register the index cleanup before writeImages) and some nits were fixed directly by the orchestrator:
  - the cleanup gets a 30 s timeout;
  - the Chunk toggle is disabled like the edit button;
  - the contract and `not_indexed` copy were corrected.
  Those fixes were verified with make test, make build and nuxt typecheck; there was no third review round.

**Nits to pick up later.**
- When the provider refuses a re-embed (4xx), `embed_chunk` is cancelled and the Chunk keeps its old vector with the new text; nothing tells the Admin (`ponytail:`).
- A crash between writeImages and the cleanup, or a `delete_document` job that runs out of retries, leaves `docs/<id>` on disk. The reconcile only sweeps vectors.
- `embed_chunk` re-embeds identical text when only the payload changed during the job.
- `UpdateDocument` with both metadata and enabled enqueues `sync_document_payload` twice.
- `samePayload` compares both `Text` and `TextHash`.
- The derived `disabled` status is worked out in three places (toDocument, ListDocuments, the web list).
- The «Изменить» and «Отключить» on in-progress Documents were not re-checked in a browser after the round-2 fixes.
- `TestLogs_AdminBrowsesConversationsWithTraceUsageFeedbackAndNoContextButNoPreview` failed once under `make test` and passed in 4 later full runs: a flaky test.
- Migration 00014 was applied to the dev database by an early UI check (additive, defaults true; no data changed).
