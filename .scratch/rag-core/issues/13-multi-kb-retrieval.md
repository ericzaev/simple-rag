# 13: Retrieval across several Knowledge Bases

**What to build:** An App attached to several Knowledge Bases, even ones with different embedding Models, retrieves from all of them and merges the results fairly. Duplicate Chunks don't waste slots, and stale vectors never reach the answer.

**Blocked by:** 05

**Status:** done

- [x] The question is embedded once per distinct embedding Model involved
- [x] Each Knowledge Base is searched on its own with its own score threshold, asking for top_k × 2 results
- [x] Results are merged across Knowledge Bases by rank (RRF), not by raw score, then cut to top_k
- [x] Chunks with the same text hash are collapsed into one (best score kept), and the citation lists every Document the Chunk appears in
- [x] Returned chunk ids are checked against Postgres in one query; deleted or disabled Chunks are dropped
- [x] Tested with two Knowledge Bases on different fake embedding Models and a file shared between them

## Comments

**Built.** Much of this came in early with 05 and was verified here:
- the question is embedded once per embedding Model;
- each Knowledge Base is searched with its own threshold for top_k×2;
- the merge is RRF (k=60).

New in 13:
- **Tie-break:** ties are broken by Knowledge Base age (`created_at, id`), then rank. Raw scores across Models aren't compared.
- **Collapsing duplicates:** Chunks with the same `text_hash` (NFKC, lower-cased, whitespace collapsed; existing column) are collapsed after the Postgres check and before the top_k cut.
  - The best-ranked copy is primary, and its RRF is the max, not a sum.
  - Copies inside one Knowledge Base share a rank.
- **Deeper search:** when a full page yields fewer than top_k distinct texts, that Knowledge Base is re-searched with a doubled limit, up to top_k×8. Each round is checked in one `ListReadyChunks`. That's one query on the common path and at most 3, and it also absorbs stale points from failed Documents (the 05 nit).
- **Contract:** `RetrievedChunk` adds:
  - `documents[]` (at most 5, best-ranked first; `documents[0]` equals the primary top-level fields);
  - `documents_total`.

  Old snapshots fall back through `Hit.AllDocuments()`.
- **Prompt:** a collapsed Chunk has a `[n] Documents:` header, then one line per Document with its Metadata, then "and K more".
- **UI:** `ChatAlsoIn` shows «Также в:» with 3 entries visible. Then a «Показать ещё N» toggle (name = visible text; aria-expanded/controls), then «и ещё K». Titles link to the Document for Admins only.

**Tests** (`chat/chat_test.go`):
- **Different Models, shared file:** 64-dim and 16-dim Knowledge Bases sharing an uploaded file. One embedding call per Model, RRF order, the shared file collapsed into one citation, and the second Knowledge Base's own threshold asserted.
- **8 boilerplate copies:** one citation with 5 listed and a total of 8; the deeper search fills top_k; ranks are shared.
- **Order of `documents`:** best-ranked first.
- `TestPreview_KnowledgeBasesAreMergedByRankNotByRawScore`, `TestPreview_RetrievalDropsHitsWithoutAChunkOfAReadyDocument` and the threshold test, from 05, still pass.
- Ticket 12's held-back test was made race-free (it waits for held, then released).

**Deviations.**
- "Best score kept" is implemented as the best-*ranked* copy's score, because raw scores across Models don't compare (ADR 0004).
- "One query" holds on the common path; deeper search adds at most 2 more.
- Tie-break is by Knowledge Base age; attach order isn't stored.
- A Chunk is collapsed only with copies the search returned, not every Chunk sharing its hash.
- The disabled-Chunk check belongs to ticket 16. `ListReadyChunks` is marked as the place to add it.

**Nits to pick up later.**
- `Hit` carries the primary Document twice (top-level fields + `documents[0]`) for back-compat.
- The AlsoIn list and the multi-Document case weren't checked in a browser.
