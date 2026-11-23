# 04: Knowledge Base and text Document indexing

**What to build:** An Admin creates a Knowledge Base with an embedding Model and chunking settings, adds a raw-text Document, watches its Document Status go from queued through indexing to ready, and can see the resulting Chunks. This is the first slice of the ingestion pipeline: Postgres row, then River job enqueued in the same transaction, then chunk, embed, and upsert to Qdrant.

**Blocked by:** 03

**Status:** ready-for-agent

- [ ] Admin can create a Knowledge Base with name, embedding Model, chunk size, overlap, separator and score threshold
- [ ] A warning is shown when the chunk size exceeds the embedding Model's max input tokens
- [ ] Each Knowledge Base gets its own Qdrant collection, reached only through an alias (ADR 0004)
- [ ] Adding a raw-text Document (title and text) creates it as `queued` and enqueues the index job in the same transaction; the job moves it to `indexing`, then `ready`, or `failed` with a reason
- [ ] Chunks are produced by the recursive splitter using the Knowledge Base settings, each with a hash of its normalized text, and are visible on the Document page
- [ ] Jobs are idempotent (upsert by chunk id); re-running an index job leaves no duplicate vectors
- [ ] Deleting a Knowledge Base removes its Documents, Chunks, collection and alias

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
