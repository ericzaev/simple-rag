# 19: App API Keys and public Chat API

**What to build:** An integrator with an App-scoped API Key chats on behalf of End Users over SSE, passes optional Metadata filters, manages End Users' Conversations and Feedback, transcribes audio, and shows answer Images through signed URLs.

**Blocked by:** 18, 06, 09, 15

**Status:** done

- [x] Admin can create and revoke API Keys scoped to one App
- [x] Sending a message requires an End User identifier and accepts an optional Conversation id and optional Metadata filters (ANDed into the effective filter); the response is SSE with the same events as the UI
- [x] Conversations are isolated per (App, End User): listing and continuing works only within one End User
- [x] Feedback can be submitted for a Message; a transcribe endpoint uses the App's speech-to-text Model
- [x] Image markers in answers and citations become signed URLs that expire after 1 hour (HMAC key derived from the master key with HKDF), plus `image_id`; a valid signature serves the image, and an expired or tampered one gets 403
- [x] Unpublished Apps can still be called with their API Key (publishing only affects Members)

## Comments

**Built:**
- **App API Keys:** migration 00018 adds `api_keys.app_id`, with the CHECK now `num_nonnulls(kb_id, app_id) = 1`, and the `app_live_` prefix. Admins create and list them with `GET/POST /api/apps/{id}/api-keys` and revoke them with the existing `DELETE /api/api-keys/{id}`. The UI is an "API-ключи" tab on the App, reusing `components/api-keys/Manager.vue`, with an SSE chat example.
- **Public chat API**, `/v1/apps/{app_id}/…` with `chat.Caller{App, EndUser}`:
  - `POST messages` is SSE with the UI's events: `start`, `message`, then `message_end` or `error`.
  - Conversations list and get.
  - Feedback.
  - `transcripts`.
  - `GET /v1/images/{id}?exp&sig`, with no key needed.
- **Conversations:** a Conversation now has either `user_id` or `end_user`. User and End User queries are separate.
- **Caller filters:** they are strict, like the extracted filters. A Knowledge Base without the field is not searched. They stay on the retry and are stored in `messages.api_filters`, shown as "Фильтры API" in the trace.
- **Signed image links:** Image markers in answers and citations are signed inside `chat`, using an HMAC key derived with HKDF from `MASTER_KEY`. Links last 1 hour and come with `image_id`. Stored text keeps plain markers.
- **Logs:** End User Conversations appear in the App logs, with an "API" badge.

**Tests:** `server/internal/chat/api_test.go` has one test per criterion. On top of that:
- strict caller filters on two Knowledge Bases, with and without Classification;
- caller filters recorded in the trace;
- valid, expired and tampered image signatures;
- markers typed by an End User never being signed;
- every API test running against an unpublished App.

EXPLAIN on the generic plan shows ordered index scans with LIMIT for both owner kinds.

**Deviations:**
- Signed image URLs are relative paths (`/v1/images/…`), as ADR 0007 writes them. A frontend on another origin has to put the API base URL in front of them. An absolute URL would need a public-URL setting, possibly with ticket 20.
- Image signing lives in `chat`, because there is no `files` module as the spec's module list has.
- End User Conversations in the App logs go a little beyond the ticket; stories 91 and 95 call for them.
- The example request uses the contract's names (`end_user`, `question`, filters as `[{field, op, value}]`), not the mockup's. There is no "Последнее использование" column.

**Nits / known gaps:**
- On the no-Category fixed reply, the trace still lists `api_filters` although nothing was searched.
- The retry without extracted filters also runs when it was the caller's strict filters that matched nothing. That costs a second search, and the trace blames the extracted filters.
- Image markers in an App's NotFoundReply or NoCategoryReply are dropped for API callers, because only retrieved Chunks' Images are allowed.
- Image links already issued stay valid for up to an hour after a key is revoked. The revoke dialog text is shared with Knowledge Base keys and doesn't mention this.
- `ListAPIKeys` still uses the `kb_id OR app_id` form. The table is admin-only and small.
- The Trace "Фильтры" row says "none" even when "Фильтры API" below it lists some.
- The screens were not checked in a browser.
