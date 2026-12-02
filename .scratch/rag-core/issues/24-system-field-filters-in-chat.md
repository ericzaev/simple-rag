# 24: System Field filters in chat

**What to build:** An API caller can narrow an answer to Documents by their System Fields: `title`, `filename`, `external_id`, `created_at`, `updated_at`. For example, a site that embeds the assistant sends `filters: [{"field": "external_id", "op": "eq", "value": "contract-2024-17"}]` with the question, and the answer comes only from that Document. Today such a condition is refused with 422 "is a System Field, which cannot filter answers".

**Blocked by:** None (can start immediately)

**Status:** done

- [x] `v1SendMessage` `filters` accepts the System Field keys, with the operators the Document list gives them (`DocumentFilter` in `openapi.yaml`):
  - `title`, `filename`, `external_id`: `eq` (exact) and `contains` (case-insensitive substring);
  - `created_at`, `updated_at`: `eq`, `gt`, `gte`, `lt`, `lte` with a `YYYY-MM-DD` value, compared by their day in UTC.
  - A wrong operator or value is a 422 with the same codes as today: `filters.<i>.op` `invalid_option`, `filters.<i>.value` `invalid_type`/`invalid_date`.
- [x] System Field conditions can be mixed with Metadata Field conditions in one `filters` list, and all of them must hold (AND), as now.
- [x] Every Knowledge Base has the System Fields. A System Field condition therefore never leaves a Knowledge Base out of the search, unlike a Metadata Field it lacks.
- [x] Retrieval resolves the System Field conditions in Postgres: per Knowledge Base, it finds the ids of the Documents that match all of them. It reuses the SQL that `documentFilter` (`knowledge/metadata.go`) builds for the Document list, so the two filters cannot drift apart. The ids go to Qdrant as one `{"key": "document_id", "match": {"any": [...]}}` condition next to the Metadata conditions. A Knowledge Base where no Document matches is not searched.
- [x] Strict, like the rest of the API filters: when nothing matches, the answer is `no_context`, and there is no retry without the filter. A Document with no `external_id` never matches an `external_id` condition.
- [x] `trace.api_filters` shows the System Field conditions as sent.
- [x] `openapi.yaml`: the `v1SendMessage` description and `MetadataCondition` list the System Field keys and their operators.
- [x] Tests through the HTTP seam:
  - `external_id eq` answers from that Document only;
  - `created_at gte` and `lt` select by date;
  - a System Field condition and a Metadata condition are ANDed;
  - an unknown `external_id` gives `no_context`;
  - a bad op or value gives 422.

## Notes

- Ids from Postgres, not System Fields copied into the Qdrant payload. With the payload approach, `updated_at` would need a payload sync on every Document change, and existing collections would need a backfill. Postgres already holds and indexes these columns.
- ponytail: the matching ids are sent inline. A broad condition (for example `created_at gte 2000-01-01` on a large Knowledge Base) sends one id per Document. If that grows large, pre-filter in Postgres only when the condition is narrow, or add System Fields to the payload.
- The `contains` operator on `title`/`filename` is a substring match (ILIKE), as in the Document list. A text Metadata Field's `contains` is Qdrant's stemmed full-text match. These are different on purpose, because the operator should mean what it already means for each key.
- Left out until someone asks:
  - System Fields in a Category's static filter and in the Classification's extracted filter (both still refuse them);
  - a `tz` for date comparisons (UTC only);
  - an `in` operator, to give several `external_id`s at once;
  - UI: Preview chat has no API filters input.

## Comments

**Built.**
- `knowledge/filter.go`:
  - `CheckAPIFilter` accepts System Fields. `CheckFilter`, which Category static filters and Classification use, still refuses them.
  - `checkSystemCondition` checks the operator first, then the value. It validates through the same `documentFilter` SQL the Document list uses.
  - `documentIDs` runs the System Field conditions in Postgres for each Knowledge Base and returns the ids of the ready, enabled Documents that match.
- `knowledge.retrieve`:
  - skips a Knowledge Base where no Document matches;
  - otherwise adds one `document_id` match-any condition (`vector.payloadCondition`).
- `searchConditions` ignores System Field keys, so a System Field condition never leaves a Knowledge Base out of the search.
- `chat.Start` validates the API filters with `CheckAPIFilter`. The retry without extracted filters keeps them, as before.
- `openapi.yaml` documents the System Field keys and their operators.
- ADR 0005 and the `postgres` skill now name retrieval's System Field pre-filter as part of the hand-built-query exception.

**Tests.** `chat/api_test.go` `TestChatAPI_TheCallersSystemFieldFiltersSelectDocumentsInEveryKnowledgeBaseAndAreAndedWithMetadata`, through the HTTP seam, covers:
- `external_id eq` answering from that Document only;
- `external_id contains` ANDed with a select Metadata condition (a Document with a NULL `external_id` is excluded);
- `created_at gte` and `lt` against a Document backdated by UPDATE, each selecting the opposite set, with the Knowledge Base that has no Metadata Fields still searched;
- an unknown `external_id` giving `no_context`;
- a Classification-extracted filter plus an unmatched `external_id`, giving `no_context` with `retried_without_filters` (the API filter survives the retry);
- the 422 cases on op and value.

**EXPLAIN** (200k Documents, 10k per Knowledge Base):
- `external_id eq` uses `documents_kb_id_external_id_key`: 1 row, 0.05 ms.
- `created_at gte` uses a bitmap scan on `documents_kb_id_id_idx` and filters the date over that Knowledge Base's rows: 7 ms.

**Deviations.**
- A blank System Field value is 422 `required`, the code Metadata conditions already use. The ticket listed no code for it.
- `trace.api_filters` shows the conditions as validated (values trimmed), not byte-for-byte as sent. Metadata conditions already work this way.
- `documentIDs` returns only ready, enabled Documents. Post-search `ListReadyChunks` applies the same rule, so nothing is lost.

**Nits to pick up later.**
- The App logs trace shows System Field conditions with the raw key and a quoted date (`created_at ≥ «2021-01-01»`). `conditionField` in `web/app/utils/metadata.ts` does not look in `systemFields`.
- A 422 `invalid_date` message carries the Document list's `key:op:value` prefix (`created_at:gte:вчера: …`).
- The test comment says dates compare by the day in UTC, but no case hits the day boundary (for example `created_at eq 2020-06-15`).
- `systemFilter` does an unchecked `c.Value.(string)`. It is safe because every caller validates the value first.
- There is no cap on the inline id list, and no payload index on `document_id`. A broad condition on a large Knowledge Base sends every id on every search round (see the `ponytail:` note).
- `vector.Condition` is overloaded with `Type: "document_id"`, and `systemFilter` round-trips the condition through the `key:op:value` string.
- Pre-existing, from ticket 23:
  - a system prompt `{{range 100000000000000}}{{end}}` runs without a time limit, on save and on every answer;
  - an App saved before templates whose prompt contains `{{` can no longer be saved for any change, because `CheckPrompt` runs on every Update.
