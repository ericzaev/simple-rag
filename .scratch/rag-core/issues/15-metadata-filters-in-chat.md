# 15: Metadata filters in chat

**What to build:** Questions like "payment terms in contracts with Ромашка for 2024" are answered from exactly those Documents. Categories can carry a static Metadata filter. Classification extracts filter values from the question. If the filters leave nothing, the search is retried once without the extracted ones.

**Blocked by:** 14, 12

**Status:** done

- [x] A Category can have an optional static Metadata filter (for example signed_at ≥ 2024-01-01)
- [x] Classification also returns Metadata filter values for the involved Knowledge Bases' schemas (it sees key, label, type and options); values are validated and invalid or uncertain ones are dropped; text values are asked for in nominative form
- [x] The effective filter is static AND extracted AND (later) API filters AND enabled = true, built per Knowledge Base and applied as a Qdrant payload filter; text fields use full-text match
- [x] If retrieval is empty, it is retried once without the extracted filters, keeping the static ones; the retry is flagged in Preview and logs
- [x] If still empty, the fixed reply is returned with no chat call and the Message is flagged `no_context`
- [x] The contracts example from the spec (current versus archive Categories, then the follow-up "а за 2023?") passes as an end-to-end test

## Comments

**Built.**
- Category static filter: `filter: MetadataCondition[]` (`{field, op, value}`), at most 20 conditions, stored in `categories.filter` jsonb (migration 00013).
  - It is checked on App PUT against the Category's Knowledge Bases' Metadata Fields. Errors land at `categories.<i>.filter.<j>.field|op|value`. System Fields are refused.
  - Ops by type:
    - text: `contains` (full-text);
    - number and date: `eq`, `gt`, `gte`, `lt`, `lte`;
    - select and multi_select: `eq` with an option key;
    - boolean: `eq`.
- Classification returns `filters`.
  - The prompt shows key, label, type, ops and options, and asks for text in nominative form.
  - The structured-output schema enumerates the field keys.
  - Invalid conditions are dropped and logged. A malformed list means no filter.
- Effective filter: static AND extracted AND enabled, built per Knowledge Base as a Qdrant payload filter (`knowledge/filter.go`, `vector.go`). On a Knowledge Base that lacks the field:
  - a static condition is skipped;
  - an extracted condition leaves that Knowledge Base out until the retry.
  - A static condition gone stale is skipped with a warning.
  - Ticket 19's API filters join `static` (a comment in `chat.start`).
- Payload indexes:
  - Each new Metadata Field enqueues a `create_payload_index` job in the same transaction. Text fields get a full-text index (word tokenizer, lowercase, Russian snowball stemmer).
  - A daily `ensure_payload_indexes` periodic job, which also runs on start, backfills any missing index.
- Retry and no-context:
  - Empty retrieval with extracted filters retries once with the static filter only.
  - `retried_without_filters` is set in `Classification` (trace), `message_end` and the logs row, and the retry is logged.
  - Still empty: the fixed reply with no chat call, and `no_context` set (reused).
- Schema safety:
  - Deleting a field, or removing an option, that a Category filter uses gets 409 `in_use`, with `used_by` of kind `category` (id = App id, name = "App / Category").
  - The App save locks the Categories' Knowledge Bases FOR SHARE and re-checks filters inside the transaction.
- UI:
  - Categories card: a «Статический фильтр» column (field, operator and value inputs by type; 422s under the inputs).
  - Trace rows «Фильтры» (category vs LLM badges) and «Повтор без фильтров».
  - A «повтор без фильтров» badge in the logs list.
  - A shared `ProvidersUsedBy` list for in-use refusals, now also shown on Metadata Field delete and option removal.

**Tests** (`server/internal/chat/filters_test.go` unless noted):
- the contracts example end to end: Ромашка 2024 → Текущие; «а за 2023?» → Архив, only Ромашка 2023;
- the retry and `no_context` with no chat call;
- extracted conditions leave out Knowledge Bases without the field until the retry;
- the startup index backfill;
- field and option removal refused while used by a Category filter;
- static filter validation (`TestUpdateApp_ACategorysStaticFilterIsCheckedAgainstItsKnowledgeBasesSchemas`);
- `vector_test.go`;
- the UI was checked in headless Chrome against throwaway services in the first pass and review round 1.

**Deviations.**
- Classification still runs only when the App has Categories or the Conversation has history (spec step 2). So an App without Categories extracts no filters from a Conversation's first question, only from follow-ups. Both correctness reviews flagged this; it was kept per the spec.
- Text conditions take only `contains`.
- The Russian stemmer is hard-coded (`ponytail:`).
- The retry embeds the question again (`ponytail:`).
- The 409 on a field delete fires even when another Knowledge Base of the same Category also has the field (conservative).
- The filter editor is inline, not the mockup's read-only line with a pencil. A year is shown as two conditions, not a range badge.
- Important findings remained after two review rounds and were fixed directly. Those fixes were verified with make test, make build and nuxt typecheck, but there was no third review round.

**Nits to pick up later.**
- When two Knowledge Bases share a key with different labels, types or options, the Classification prompt lists only the first. A valid option of the second may then be dropped.
- Until a new field's index job runs, text `contains` is a case-sensitive substring match.
- `CreateField` has no in-use check. A same-key field of another type added to another of the Category's Knowledge Bases makes the static condition skipped there (with a warning).
- `knowledge.sql` queries `categories`, which is apps' table. This works around an import cycle.
- `ErrUsedByCategories` squeezes into `ModelUsage` (id = App id), so `UsedBy.vue` keys its rows by index.
- `providers/UsedBy.vue` and `DeleteConfirm.vue` (and their i18n keys) now serve Metadata Fields too and could move to a shared area.
- One answer loads the Knowledge Bases' Metadata Fields up to three times (classify, then Retrieve ×2).
- The round-2 UI copy fixes weren't re-checked in a browser.
