# 16: Document lifecycle: enable, disable, edit Chunks, delete, reconcile

**What to build:** An Admin can take a Document out of answers without deleting it, fix individual Chunks, and delete Documents cleanly. A nightly reconcile keeps Qdrant consistent with Postgres.

**Blocked by:** 04

**Status:** ready-for-agent

- [ ] Admin can disable and enable a Document; disabled Documents are excluded from retrieval
- [ ] Admin can edit a Chunk's text (it is re-embedded) and disable a single Chunk
- [ ] Deleting a Document returns immediately and a background job removes its vectors, original file and Images
- [ ] A nightly reconcile job deletes vectors whose Chunk no longer exists in Postgres (tested by planting an orphan)
- [ ] All these changes are enqueued as idempotent jobs in the same transaction as the change

## Comments

- From 04: Chunks have no `enabled` column yet, and the Qdrant payload `enabled` is always true. Both belong to this ticket.
