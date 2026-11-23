# 06: Published Apps, Member chat and logs

**What to build:** Members see the list of Published Apps and chat with them. Conversations are kept, can be resumed, and use the App's history window. Users rate answers. Admins browse each App's Conversation logs. Preview stays out of the logs.

**Blocked by:** 05, 02

**Status:** done

- [x] Admin can publish and unpublish an App; Members see only Published Apps, Admins see all
- [x] A User can start, list and resume their own Conversations; the last N Messages (App history window) are sent to the chat Model
- [x] Users cannot see other Users' Conversations
- [x] A User can give 👍 or 👎 Feedback on an answer Message and change it
- [x] Admin can browse an App's Conversations with question, answer, retrieved Chunks, tokens, latency, Feedback and the no-context flag
- [x] Preview Conversations never appear in the logs

## Comments

**Built.**
- Publish and unpublish an App: `PUT /api/apps/{id}/published`, with a badge and button on the App page and a badge on the list.
- Visibility has one home, `apps.ListVisible`/`GetVisible`. Members get only Published Apps and a 404 otherwise, including their old Conversations and Feedback after an unpublish. Admins see everything.
- Member chat: `POST /api/apps/{id}/messages`. It streams the same SSE as Preview (`message_end` without `trace`) and shares Preview's pipeline and SSE writer.
- Conversations:
  - `GET /api/apps/{id}/conversations` lists the caller's own Conversations, most recent activity first, with an opaque `(updated_at, id)` cursor.
  - `GET /api/conversations/{id}` resumes one; it is owner-only.
  - Messages are ordered by id, and the question's id is allocated before the answer's.
- History window: the last N Messages, trimmed so roles strictly alternate. Orphan answers and unanswered questions are dropped, and `[n]` markers are stripped from history answers.
- Feedback: `PUT /api/messages/{id}/feedback` takes up or down and can be changed. Questions and Preview answers are a 404.
- Logs (admin-only):
  - `GET /api/apps/{id}/logs` lists Conversations with the user's email, first question, message count, 👍/👎 counts, the no-context flag, total tokens and mean `latency_ms`.
  - `GET /api/logs/{id}` shows each answer's snapshot of retrieved Chunks (`messages.chunks` jsonb), usage, timing and Feedback. Preview is excluded everywhere.
- UI:
  - The `/chat` home and a `/chat/:appId/:conversationId` screen with a Conversation list.
  - 👍/👎 under every answer; hidden right after a client-side Stop until the Conversation is re-read.
  - Members see sources without scores or links.
  - The App page is split into a settings/Preview tab and a Logs tab: a table plus a `?c=` detail panel with the trace.
  - The streaming, answer and trace code is shared with Preview (`useChat`, `components/chat/*`).

**Tests.** All in `server/internal/chat/conversations_test.go`:
- published visibility, including after an unpublish;
- the history window and resume, with paging and the order change;
- alternating history with an odd window and an empty answer;
- a late-saved answer keeps its place;
- other users get 404;
- Feedback, including that Preview answers can't be rated;
- logs with trace, usage, latency and no-context, without Preview.

The UI was checked in headless Chrome as an Admin and two Members, in round 1 against the dev DB and in round 2 against throwaway containers. EXPLAIN: every list and history query uses an index scan, under 1 ms at 20k Conversations.

**Deviations.**
- The Member App list is a separate `GET /api/chat/apps` summary, so the system prompt and model settings aren't exposed.
- Logs rows are Conversations, not single Messages. Latency in the list is the mean per Conversation.
- Logs filters and CSV export are not built.
- Preview still stores Conversations with `preview = true` and is filtered out everywhere.
- Feedback can be changed but not cleared.
- Migration 00006 was edited in place during review. A dev DB that ran the earlier 00006 must be reset.

**Nits to pick up later.**
- Preview rows saved by 05's code have answer id < question id, so after the order-by-id change they read back as [answer, question]. This only affects pre-06 dev data (user decision: nit; reset the dev DB).
- Clearing Feedback isn't possible.
- After a turn the sidebar reloads page 1, losing pages already loaded with "Load more".
- "New conversation" doesn't reset after a first question that failed before `start` (the URL is unchanged).
- `messages.updated_at` is written but never read.
- The Abandon path's NULL timing has no test.
- Duplicated paging/limit code, and the `first_question` subquery appears in two queries.
- Positional booleans: `answerStream{…, true}`, `toMessages(…, true)`.
- `knowledge.Hit` carries the json tags of chat's stored shape.
- `Conversation.UserEmail` is set only by Log.
- Type aliases are split between `useApi.ts` and `useChat.ts`.
- `in-progress` is not in `docs/agents/triage-labels.md` (the orchestrate skill uses it).
