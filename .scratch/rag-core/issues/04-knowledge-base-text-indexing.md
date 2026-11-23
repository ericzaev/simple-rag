# 04: Knowledge Base and text Document indexing

**What to build:** An Admin creates a Knowledge Base with an embedding Model and chunking settings, adds a raw-text Document, watches its Document Status go from queued through indexing to ready, and can see the resulting Chunks. This is the first slice of the ingestion pipeline: Postgres row, then River job enqueued in the same transaction, then chunk, embed, and upsert to Qdrant.

**Blocked by:** 03

**Status:** done

- [x] Admin can create a Knowledge Base with name, embedding Model, chunk size, overlap, separator and score threshold
- [x] A warning is shown when the chunk size exceeds the embedding Model's max input tokens
- [x] Each Knowledge Base gets its own Qdrant collection, reached only through an alias (ADR 0004)
- [x] Adding a raw-text Document (title and text) creates it as `queued` and enqueues the index job in the same transaction; the job moves it to `indexing`, then `ready`, or `failed` with a reason
- [x] Chunks are produced by the recursive splitter using the Knowledge Base settings, each with a hash of its normalized text, and are visible on the Document page
- [x] Jobs are idempotent (upsert by chunk id); re-running an index job leaves no duplicate vectors
- [x] Deleting a Knowledge Base removes its Documents, Chunks, collection and alias

## Comments

**Hand-off from 03 (in-use deletion of Models).**
- Reference the embedding Model with `knowledge_bases.embedding_model_id … REFERENCES models (id) ON DELETE RESTRICT`.
- In `server/queries/provider.sql`, replace the `WHERE false` placeholder arm of `ListModelUsages` with `SELECT embedding_model_id, 'knowledge_base', id, name FROM knowledge_bases`, then run `make gen`.
- Add `TestDeletingAnEmbeddingModelUsedByAKnowledgeBase_IsRefusedWithIt`:
  - `DELETE /api/models/{id}` and `DELETE /api/providers/{id}` each return 409 `in_use` with `used_by == [{kind:"knowledge_base", id, name}]`;
  - the Model's `used_by` lists the Knowledge Base;
  - deleting succeeds once the Knowledge Base is gone.
- Also from 03:
  - add a provider method that resolves a Model id to a `provider.Target` with its decrypted key, next to `Service.open`;
  - add `GET /api/models?type=` for model pickers.

**Built (orchestrator, on close).**
- Knowledge Base CRUD with an embedding Model (FK RESTRICT), chunking, separator and threshold. A probe embedding sets `vector_size`. Each Knowledge Base gets a Qdrant collection `kb_<id>_v1` behind alias `kb_<id>` (REST client). `warnings` flags a chunk_size above the Model's max input.
- Raw-text Documents go queued → indexing → ready or failed through River `index_document`, enqueued in the same transaction:
  - the job is idempotent, with stable chunk ids and stale ones deleted, and has an 8 MiB body limit via `x-max-body-bytes`;
  - a shutdown snoozes the job instead of failing the Document;
  - a final failure deletes the Document's Chunks;
  - a sweep, `fail_interrupted_indexing`, fails orphaned indexing.
- Deleting a Knowledge Base drops its vectors in a job.
- Renaming an embedding Model used by a Knowledge Base is a 409 `in_use`.
- Hand-off from 03 done: usages, `provider.Service.Resolve`, `GET /api/models?type=`.
- UI: Knowledge Bases list and create, the Knowledge Base page with Documents (polling, status filter, add text), settings with a live warning, and the Document page with Chunks.

**Tests.**
- `internal/knowledge/knowledge_test.go`:
  - create, invalid settings, warning, alias, probe failure;
  - text Document lifecycle and failure, paging and filter;
  - idempotent re-run, Knowledge Base delete cleanup;
  - long text and body limits;
  - Qdrant rejection without Chunks;
  - interrupted indexing and resume on restart;
  - snooze on cancel.
- `internal/chunk`: the splitter, the token estimate for every script, overlap across a cut.
- `internal/provider`: in-use delete and rename, the picker.
- The UI was checked in headless Chrome with a local embedding stub (round 1). The round-2 UI fixes are checked by typecheck and build only.

**Deviations.**
- Token counting is a per-character estimate (¼ ASCII, ¾ for 2-byte, 1½ wider), not tiktoken. It is marked `ponytail:`.
- The Qdrant client is REST.
- The Document status filter was built ahead of ticket 12.
- The pager shows "Показано: N".

**Nits to pick up later.**
- The sweep matches `args->>'document_id'` without River's GIN index; use `@>`.
- Failed Documents may leave Qdrant points behind. Retrieval must check chunk ids against Postgres (see 05), or the reconcile in 16 cleans them.
- The rename guard is check-then-update, so it can race a KB create.
- `warningText` falls back to English when the models list fails to load.
- A crash between CreateCollection and the row insert could orphan a collection.
- `IndexDocument` takes a flag argument.
- Code is duplicated in the KB and Document page loaders and in the chunking fields.
- `writeError` keeps growing.
- `ListKnowledgeBases` is unpaginated.
