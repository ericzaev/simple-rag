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
