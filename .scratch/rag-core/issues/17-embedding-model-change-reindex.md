# 17: Changing a Knowledge Base's embedding Model

**What to build:** An Admin switches a Knowledge Base to another embedding Model after confirming. Re-indexing runs in the background with visible progress, search keeps working on the old vectors meanwhile, and nothing added during the re-index is lost.

**Blocked by:** 04

**Status:** done

- [x] After confirmation, a new collection is built in the background with the new Model; progress is visible
- [x] During the re-index, retrieval keeps using the old collection through the alias
- [x] Documents created or changed during the re-index are written to both collections
- [x] The alias is switched only when the Knowledge Base has no pending indexing jobs; the old collection is dropped afterwards
- [x] Tested by adding a Document in the middle of a re-index and finding it after the switch

## Comments

**Built:** `PUT /api/knowledge-bases/{id}/embedding-model` (202; 409 `reindex_in_progress`; 422 `invalid_option`/`not_applicable`/`unchanged`; 502 on a failed probe) and a nullable `reindex {status, embedding_model_id, done, total, error}` on `KnowledgeBase`. Vectors live in versioned collections `kb_<id>_v<n>` behind the alias `kb_<id>`. A `reindex_knowledge_base` job (carrying its version) copies every Chunk into the next version. Every vector write path (index, Chunk edit, payload sync, delete, payload index, reconcile) goes through `eachCollection`, which writes both collections with each one's own Model. A `switch_knowledge_base_collection` job snoozes until no vector write for the KB is pending, then switches the alias and drops the old version. A failed re-index keeps the old Model and collection. `FailInterruptedWork` sweeps re-indexes whose job is gone and whose row has not changed for 10 minutes. UI: a Model picker and confirm modal in the KB settings, a "Переиндексация" card with progress (`ReindexBar`), polling until the switch, and a badge in the KB list.

**Tests:**
- `server/internal/chat/reindex_test.go`: adds a Document, edits a Chunk and deletes a Document mid re-index (with a transient 503 from the new Model), then finds them after the switch; the alias is on `_v2` and `_v1` is dropped. Also covers validation, failure, retry and a stale job from a failed re-index.
- `server/internal/knowledge/reindex_test.go`: the interrupted-re-index sweep.

**Deviations:**
- ADR 0004 says the switch waits until "no indexing jobs left in the queue". It waits only for `available`/`pending`/`running` write jobs, not `retryable`/`scheduled` ones, which may be hours away on backoff. Those read the collections when they run and write the new one after the switch, so nothing is lost. The ADR wording could be softened.
- A write to the new collection that fails permanently (or on its last attempt) fails the re-index rather than the Document.
- Re-indexing to the current Model is rejected (`unchanged`).
- The mockup's "Коллекция" row and the "alias" wording are left out: collection names are not in the contract. The mockup's "chunking change triggers re-index" warning is not added, because it contradicts current behaviour.

**Nits / known gaps:**
- Between `SwitchAlias` and the row update, a search with an old-Model vector against a new collection of a *different* dimension is retried (`switchRetries`), but with the *same* dimension it can return wrong-Model hits for those milliseconds (`ponytail:` note).
- `reindex.error` is the server's English text, shown as-is in the Russian UI.
- `Retrieve`'s retry and the sweep's age check are lightly tested. The stale-job test does not reliably fail on the old code.
- Smells left: `ptr` duplicated with chat.go; Chunk→Point building duplicated between `EmbedChunk` and `copyChunks`; `vector.Collection{KB, Version}` built in several places; `ListChunksToCopy` serves two purposes (cursor page / id re-check); `Reindex.Status` is a plain string; raw Qdrant helpers in the chat test instead of testkit; `time.Sleep(1500ms)` tied to the 1 s snooze; `eachCollection` reads the row at least twice per write.
- The KB page keeps polling every 2 s through a run of 5xx answers.
- The screens were not checked visually; the Chrome extension was not connected.
