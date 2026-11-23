# 13: Retrieval across several Knowledge Bases

**What to build:** An App attached to several Knowledge Bases, even ones with different embedding Models, retrieves from all of them and merges the results fairly. Duplicate Chunks don't waste slots, and stale vectors never reach the answer.

**Blocked by:** 05

**Status:** ready-for-agent

- [ ] The question is embedded once per distinct embedding Model involved
- [ ] Each Knowledge Base is searched on its own with its own score threshold, asking for top_k × 2 results
- [ ] Results are merged across Knowledge Bases by rank (RRF), not by raw score, then cut to top_k
- [ ] Chunks with the same text hash are collapsed into one (best score kept), and the citation lists every Document the Chunk appears in
- [ ] Returned chunk ids are checked against Postgres in one query; deleted or disabled Chunks are dropped
- [ ] Tested with two Knowledge Bases on different fake embedding Models and a file shared between them
