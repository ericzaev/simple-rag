# One Qdrant collection per Knowledge Base, behind an alias

Each Knowledge Base has its own Qdrant collection, and the app reaches it only through an alias. Every Knowledge Base can use a different embedding Model and therefore a different vector dimension, and one collection cannot mix dimensions. To change the embedding Model, we build a new collection in the background, switch the alias once it is ready and drop the old one, so search keeps working throughout. A single shared collection filtered by `kb_id` would mean one dimension for the whole instance and in-place re-indexing.

## Consequences

- During a re-index, Document writes go to both the old and the new collection. The alias is switched only once that Knowledge Base has no indexing jobs left in the queue, so no Document added mid-reindex is lost.
- Postgres is the source of truth. Every change enqueues an idempotent River job in the same transaction (upsert or delete by chunk id). After a search, the returned chunk ids are checked against Postgres so deleted or disabled Chunks are dropped, and a nightly reconcile removes orphans.
- Score threshold is set per Knowledge Base rather than per App, because score distributions differ between embedding Models. When one search covers several Knowledge Bases, the results are merged by rank (RRF), not by raw score.
