# 14: Classification and Standalone Question

**What to build:** An Admin defines Categories on an App. Each User question (and each follow-up) goes through one Classification call that picks a Category and writes a Standalone Question. Retrieval runs only on that Category's Knowledge Bases, using the Standalone Question. Follow-ups like "and for 2023?" work.

**Blocked by:** 06, 13

**Status:** done

- [x] Admin can define Categories (name, description, one or more of the App's Knowledge Bases) and choose a separate chat Model for Classification
- [x] Classification runs when the App has Categories or the Conversation has history; one call returns the Category and the Standalone Question; Apps with no Categories and no history skip it
- [x] The Standalone Question is what gets embedded; the chat Model still receives the User's original question
- [x] An unknown Category in the output is treated as "no Category"; the App's configured behaviour applies (search all Knowledge Bases, or reply with a fixed text)
- [x] If the Classification Model lacks structured output, JSON mode with validation and one retry is used; if parsing still fails, the no-Category behaviour applies and the failure is logged
- [x] The current date is passed to Classification
- [x] Preview and logs show the Category, the raw question and the Standalone Question

## Comments

**Built.**
- App fields, part of the whole-App PUT:
  - `categories[]` `{name (one line, unique ignoring case), description (required), knowledge_base_ids ⊆ App's}`;
  - `classification_model_id` (null means the chat Model; FK RESTRICT, in-use kind `app`);
  - `no_category_reply` (null means search all Knowledge Bases).
- Storage: `categories` + `category_knowledge_bases`.
  - The subset rule is enforced by a composite FK to `app_knowledge_bases`, with a cascade.
  - Names have a unique index on `(app_id, lower(name))`.
  - A Category emptied by a Knowledge Base delete is left out of Classification.
- Classification (`chat/classify.go`) runs when the App has (non-empty) Categories or the Conversation has history.
  - One call. Its prompt gets Category names and descriptions (one-lined), today's date in `TIMEZONE` (IANA, default UTC), the history window and the question.
  - Output: `json_schema` with a Category enum when the Model supports structured output, else JSON mode, with one retry.
  - On an unknown Category or a parse failure, the no-Category behaviour applies: fixed reply (no retrieval, no answer call) or search all.
  - On a provider outage, it searches all Knowledge Bases with the raw question (never the fixed reply), marks `failed`, and logs it.
- The Standalone Question is embedded and searched only in the Category's Knowledge Bases. The chat Model gets the original question.
- `Classification` (category, question, standalone_question, failed, error, fixed_reply, classification_ms, usage) is stored in `messages.classification`.
  - It's shown in `PreviewTrace.classification`, the log detail, and `message_end.category`/`standalone_question`.
  - The logs list has `categories[]` and `no_category`, and `total_tokens` and `latency_ms` include Classification.
- Preview can continue its own Conversation (`conversation_id`), so follow-up rewriting shows there.
- UI:
  - a Categories card: inline rows, reorder, KB multi-select, an empty state with action, warnings for empty Categories, the no-Category radios plus text, and the not-found reply moved here per the mockup;
  - a Classification Model picker;
  - trace rows: Category (only when the App has Categories), Standalone Question, failure, fixed reply, classification ms and tokens;
  - a «Категория» column and a «без категории» badge in the logs list.
- `useApiErrors` now strips a trailing list index, so `…ids.<j>` errors show under the list field (they used to be dropped by UForm).

**Tests.**
- `apps_test.go`: the Categories round trip and validation; detach refused unless the KB is dropped from Categories in the same PUT; a KB delete cascades; Classification Model in use.
- `chat/classification_test.go`:
  - runs only with Categories or history;
  - the worked example (а за 2023? → Ромашка 2023, Архив; Standalone Question embedded, original question to the chat Model, date in `TIMEZONE`);
  - an unknown Category leads to search-all or the fixed reply;
  - without structured output: JSON mode, retry, fallback, logged, with tokens in the logs;
  - an outage searches everything;
  - Preview follow-ups;
  - an empty Category is left out.
- `server_test.go`: TIMEZONE validation.
- The UI was checked in headless Chrome in round 1 against throwaway containers.

**Deviations.**
- Categories have no ids: the whole list is replaced on save, and logs keep Category names as snapshots.
- A provider outage degrades to search-all instead of failing the answer.
- The retry runs whether or not the Model has structured output.
- Category reordering was added (display order).
- The Classification Model defaults to the App's chat Model.
- **Review round 2 was not run** (the user stopped the loop after this commit). Round-1 findings were all fixed and re-verified with make test, make build and nuxt typecheck.

**Nits to pick up later.**
- Classification tokens are not in `message_end.usage`, only in the trace and the logs.
- No Category filter on the logs list.
- `chat.Classification` doubles as the jsonb storage format, and its `Time` is stored in nanoseconds.
- Round-1 UI fixes and the last contract follow-ups weren't re-checked in a browser.
- `validation.taken` is now generic («Такое значение уже есть»), which also changes the Metadata key message.
