# 17: Changing a Knowledge Base's embedding Model

**What to build:** An Admin switches a Knowledge Base to another embedding Model after confirming. Re-indexing runs in the background with visible progress, search keeps working on the old vectors meanwhile, and nothing added during the re-index is lost.

**Blocked by:** 04

**Status:** ready-for-agent

- [ ] After confirmation, a new collection is built in the background with the new Model; progress is visible
- [ ] During the re-index, retrieval keeps using the old collection through the alias
- [ ] Documents created or changed during the re-index are written to both collections
- [ ] The alias is switched only when the Knowledge Base has no pending indexing jobs; the old collection is dropped afterwards
- [ ] Tested by adding a Document in the middle of a re-index and finding it after the switch
