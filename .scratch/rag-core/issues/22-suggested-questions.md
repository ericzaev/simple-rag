# 22: Suggested Questions

**What to build:** An answer in chat can end with up to 3 buttons, each holding a Suggested Question: a short question the User might ask next. Clicking one sends its text as the User's next question, as if typed. An Admin turns this on per App.

**Blocked by:** 14, 19

**Status:** done

- [x] App setting "Suggested Questions" (on/off, off by default), part of the whole-App PUT
- [x] After the answer finishes streaming, one `ChatJSON` call on the App's Classification Model (which defaults to the chat Model) returns 0–3 Suggested Questions. Its input is the question, the answer and the retrieved Chunks, so the suggestions stay answerable from the Knowledge Bases. Suggestions are in the language of the User's question
- [x] The output is validated: blank, duplicate or overlong items are dropped and at most 3 are kept. A failed or unparseable call means no buttons, the answer is unaffected, and the failure is logged
- [x] No Suggested Questions after a fixed reply (no-Category reply, not-found reply)
- [x] The stream carries a `suggestions` event after `message_end` (the answer is done and Stop is gone while they are written), then closes. Suggestions are stored on the Message, so a reloaded Conversation shows them on its last answer
- [x] UI: the buttons sit under the last assistant Message only. They go away once the User sends anything. Clicking one sends it as a question. They work in Preview, member chat and published Apps, are keyboard-reachable, and wrap on narrow screens
- [x] The public Chat API returns `suggestions` (in streaming and non-streaming responses)
- [x] The Preview trace and the logs show the Suggested Questions with the call's ms and tokens. `total_tokens` and `latency_ms` include the call

## Notes

- This needs a new GLOSSARY term: **Suggested Question**, a question the system offers under an answer for the User to ask next (Russian UI: «предложенный вопрос»).
- The call runs on the Classification Model to keep it cheap and fast, and it reuses structured output / JSON mode the same way Classification does.
- A per-App custom prompt and a configurable count are left out until someone asks.

## Comments

**Built.**
- App setting `suggested_questions` (boolean, default false) in the whole-App PUT/POST. Migration 00019 adds `apps.suggested_questions` and `messages.suggestions` jsonb, which is limited to answers by a CHECK and stores questions, failed, error, time and usage the way `classification` is stored.
- `chat/suggest.go`: `Turn.Suggest` makes one `ChatJSON` call on the Classification Model (null means the chat Model). The prompt gets the retrieved Chunks, the Standalone Question when Classification ran (otherwise the raw question) and the answer, with citation and Image markers stripped.
  - Checking the reply: list markers, citation markers and one matching pair of quotes are stripped. Blank items, items over 200 characters, items with an Image marker and repeats are dropped; a repeat ignores case, spacing and trailing punctuation, and includes a repeat of the question itself. At most 3 are kept.
  - A failure (provider error, no reply within 30 s, wrong JSON) is logged with `WarnContext` and recorded as `failed`. The answer is never affected.
- Stream order: `message_end` is sent as before the ticket, then the call runs, then at most one `suggestions` event, then the stream closes. The turn is done at `message_end`, so Stop is gone and the User can ask again.
  - The call runs detached from the client (`WithoutCancel`, 30 s), so a User who leaves or asks the next question still gets the suggestions stored, and their tokens counted.
  - The call is skipped when the answer could not be saved.
  - Member chat and `/v1` get the event only when at least one Suggested Question survived. Preview always gets it, with `trace`, so failures and empty results show there.
- `Message.suggestions` (never null) appears in `getConversation`, `v1GetConversation` and `getLog`. `PreviewTrace.suggestions` appears in `getLog`, and in the Preview through the event. The `total_tokens` and `latency_ms` totals in the logs list include the call.
- UI:
  - the App form has a «Предложенные вопросы» checkbox;
  - buttons (a dedicated `suggestion` UButton variant in `app.config.ts`) appear under the last answer only. They go away on any send and are hidden during voice input. A click sends the text through the Composer;
  - `useChat` reads the stream past `message_end`, and a new question aborts the old stream's wait;
  - the trace shows the questions, a failure badge, ms and tokens.
- GLOSSARY: Suggested Question. uiux skill: «предложенный вопрос».

**Tests.** `chat/suggestions_test.go` covers:
- the setting being off by default;
- the event as the last event after `message_end`, and the questions stored and returned on reload;
- the prompt's contents;
- Classification Model vs chat Model, and JSON mode without structured output;
- cleaning and checking the reply;
- failures (not JSON, wrong shape, provider 500);
- fixed replies and cut-off answers;
- the Standalone Question on a follow-up turn;
- leaving during the call (still stored and counted);
- a failed answer save;
- the `/v1` stream and conversation;
- the log totals.

The UI was checked in headless Chrome against throwaway containers: Preview, member chat, keyboard, reload, 375 px, a failure, and a new question sent while suggestions were pending.

**Deviations.**
- The event comes after `message_end`, not before as the ticket first said; the criterion was amended in review round 1. Otherwise Stop stayed up for the extra call, and pressing it left the client and the stored answer disagreeing.
- `/v1` has no non-streaming send, so "non-streaming responses" means `v1GetConversation` returning `messages[].suggestions`.
- The Preview always receives the `suggestions` event with `trace`; member chat and `/v1` receive it only when there is at least one question.
- Not asked for:
  - the Standalone Question is used in the prompt;
  - repeats of the question are dropped;
  - buttons are hidden during voice input;
  - the trace timing line was split into `timingValue` + `totalMs`.

**Nits to pick up later.**
- The tokens for Suggested Questions are not in `message_end.usage` (the same nit as Classification).
- `/v1` streams now stay open one LLM call longer when the setting is on. After the client leaves, the handler stays open until the call ends, at most 30 s.
- If the stream breaks while `message_end` itself is being sent, no suggestions call is made.
- `Suggestions` (Go, the DB, the event) and `SuggestedQuestions` (OpenAPI, the setting) are two names for one concept. Classification and Suggestions repeat the same model-call record (Failed, Error, Time, Usage) and the same per-step sums in `ListAppLogs`.
- Duplication left in place:
  - `Trace.vue` builds the usage line three times;
  - the `:suggest=` expression is in both Preview.vue and the chat page;
  - the parents read `busy`/`ask` off the Composer's `defineExpose`;
  - the `WithoutCancel` + 10 s store timeout repeats `save`.
- Smaller naming and structure points:
  - `suggested()`/`toSuggestions()` in httpapi;
  - `sq` in Trace.vue;
  - `streaming` in `useChat` now means "an answer is being written" rather than "the stream is open";
  - the handler orchestrates Answer → Save → Suggest itself.
