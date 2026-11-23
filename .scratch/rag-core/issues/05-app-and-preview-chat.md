# 05: App and Preview chat

**What to build:** An Admin creates an App (system prompt, chat Model, temperature, max tokens, top_k, attached Knowledge Bases) and asks it questions in the Preview. The answer streams in over SSE, cites the Chunks it used, and the Preview shows the retrieved Chunks with their scores. This is the first end-to-end RAG path.

**Blocked by:** 04

**Status:** done

- [x] Admin can create and edit an App with system prompt, chat Model, temperature, max tokens, history window, top_k and attached Knowledge Bases
- [x] Preview: the question is embedded, the Knowledge Base is searched with its threshold, and the chat Model answers from context with [n] citations
- [x] The answer streams as SSE message deltas and ends with an event carrying the message id, citations (Document title, Chunk text, score) and usage when the Model supports streamed usage
- [x] The Preview trace shows the retrieved Chunks with scores and timing
- [x] When nothing passes the threshold, the App's configured "not found" reply is returned and no chat call is made (verified against the fake server)
- [x] The prompt instructs the model to answer only from context, answer in the question's language, and decline to count or total across documents
- [x] Closing the stream cancels the upstream chat request; the partial answer is saved and flagged
- [x] The web client reads SSE with fetch and ReadableStream (POST plus cookie), not EventSource

## Comments

**Hand-off from 03 (in-use deletion of Models).**
- Reference the chat Model with `apps.chat_model_id … REFERENCES models (id) ON DELETE RESTRICT`. Do the same later for the Classification and speech-to-text model columns.
- Add an `UNION ALL` arm with kind `app` to `ListModelUsages` in `server/queries/provider.sql`.
- Add a test like the one in 04, with `kind:"app"`.
- Temperature and max tokens are not yet sent by `provider.StreamChat`; add them here.
- From 04:
  - Postgres Chunks are written before Qdrant, so a `failed` Document can still have Chunks. Retrieval must keep only Chunks whose Document is `ready`.
  - Use `provider.Service.Resolve(ctx, modelID)` to get a `Target`.
  - The models picker is `GET /api/models?type=`.
- From 04 review: a failed Document may leave Qdrant points behind after its Chunks are deleted. Retrieval must drop any point whose chunk id has no Chunk row of a `ready` Document (spec: "returned chunk ids are checked against Postgres").

**Built (05).**
- Apps CRUD: `GET/POST /api/apps` and `GET/PUT /api/apps/{id}`. It stores the system prompt, the chat Model (FK RESTRICT, with an `app` arm in model usages), temperature, max tokens, history window, top_k, the not-found reply and the attached Knowledge Bases.
- Preview: `POST /api/apps/{id}/preview`, an SSE stream of `start` → `message`* → `message_end` | `error`.
  - The question is embedded once per embedding Model.
  - Each Knowledge Base is searched with its own threshold for top_k×2.
  - Hits are checked against Chunks of `ready` Documents, then merged by RRF (k=60) and cut to top_k.
  - The answer comes from a numbered context with fixed rules, and `[n]` citations are resolved.
  - `message_end` carries the citations, usage (or null) and the trace (Chunks, retrieval_ms, generation_ms).
- When nothing passes the threshold, the reply is the not-found text with no chat call.
- When the client leaves, the upstream request is cancelled and the partial answer is saved with `interrupted`. A client that leaves before `start` still gets an empty interrupted answer.
- `provider.StreamChat` now sends temperature and max_tokens (`ChatParams`).
- Errors share one mapper, `errorResponse`. The SSE `error` event carries code, message and request_id. A new `canceled` code (status 499) is never logged.
- UI: the Apps list, `/apps/new` and `/apps/{id}` (the settings form plus the Preview panel).
  - Answers stream in, and `[n]` and `[1, 3]` become links to the Sources.
  - Each answer has a "Как получен ответ" trace with scores and timing.
  - The no-context case gets a badge.
  - Stop, Clear and navigating away abort the fetch and mark the answer "Ответ прерван".
  - The stream is read with fetch, TextDecoderStream and `eventsource-parser`.

**Tests.**
- `internal/apps`: create and edit with every setting; invalid settings and unique names; deleting a chat Model in use.
- `internal/chat`:
  - a cited streamed answer and the threshold;
  - ready-only retrieval and orphan points;
  - null usage;
  - not-found without a chat call;
  - the prompt rules and parameters;
  - a stream close that cancels and saves;
  - a mid-answer failure with request_id;
  - the RRF merge order.
- The UI was checked in headless Chrome against a local stack in round 1. Round-2 UI fixes are checked by typecheck and build only.
- EXPLAIN on `ListReadyChunks` (50k Chunks): a `chunks_pkey` index scan, 0.18 ms.

**Deviations.**
- SSE event names follow the nuxt skill (`message`, `message_end`), plus `start` and `error`.
- RRF is already in, ahead of ticket 13. Deduplication by text hash and the two-embedding-Model test remain 13's.
- Preview stores a Conversation (`preview = true`) with its question and answer Messages. Ticket 06 must filter these out of the logs. Messages don't yet store the trace, citations or usage.
- `GET /api/conversations/{id}` was added early (admin-only, the owner only); ticket 06 opens it up.
- `history_window` is stored but not used yet: each Preview question is its own Conversation. There is no App delete endpoint.
- The not-found reply sits in "Модель и промпт" because Categories don't exist yet. Name and description get their own card. Sources lists only the cited Chunks; the trace lists all of them. Answers render as plain text, not Markdown.
- Added the `eventsource-parser` dependency; renamed `useEmbeddingModels` to `useModels(type)`.

**Nits to pick up later.**
- Every request sends `temperature` and `max_tokens`, so OpenAI reasoning Models (o-series, gpt-5) reject the request with a 502. They need `max_completion_tokens`, or the params left out per Model (user decision: defer).
- Each Knowledge Base fetches only top_k×2 points, and stale points (from failed Documents) are dropped after the cut. Enough of them can push out good Chunks and trigger the not-found reply. For 13 or 16: re-query or oversample, and the reconcile (user decision: defer).
- Tied RRF ranks are broken by raw score, which doesn't compare across embedding Models.
- `NotFoundReply`, `SystemPrompt` and the Preview question aren't trimmed, so a whitespace-only question gets embedded.
- The client schema lacks `description` max 2000.
- Any `[digits]` in an answer is styled as a citation, for example `[2024]`.
- A disconnect between StartPreview and `start` (Abandon) has no test.
- Duplicated `ErrNameTaken`/`ValidationError`/`isViolation` across modules, with `writeError` arms per module.
- The nine App fields are repeated across param structs. Role is a bare string. `kbName` and the citation/trace row markup are duplicated in the web code.
- The `Form.vue` labels are 11px/400 against the 12px/600 token, and the textarea class is inline instead of in `app.config.ts`.
