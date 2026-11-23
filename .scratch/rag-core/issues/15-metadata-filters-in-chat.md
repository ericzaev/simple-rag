# 15: Metadata filters in chat

**What to build:** Questions like "payment terms in contracts with Ромашка for 2024" are answered from exactly those Documents. Categories can carry a static Metadata filter. Classification extracts filter values from the question. If the filters leave nothing, the search is retried once without the extracted ones.

**Blocked by:** 14, 12

**Status:** ready-for-agent

- [ ] A Category can have an optional static Metadata filter (for example signed_at ≥ 2024-01-01)
- [ ] Classification also returns Metadata filter values for the involved Knowledge Bases' schemas (it sees key, label, type and options); values are validated and invalid or uncertain ones are dropped; text values are asked for in nominative form
- [ ] The effective filter is static AND extracted AND (later) API filters AND enabled = true, built per Knowledge Base and applied as a Qdrant payload filter; text fields use full-text match
- [ ] If retrieval is empty, it is retried once without the extracted filters, keeping the static ones; the retry is flagged in Preview and logs
- [ ] If still empty, the fixed reply is returned with no chat call and the Message is flagged `no_context`
- [ ] The contracts example from the spec (current versus archive Categories, then the follow-up "а за 2023?") passes as an end-to-end test
