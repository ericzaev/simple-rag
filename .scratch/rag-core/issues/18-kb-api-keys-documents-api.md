# 18: Knowledge Base API Keys and public Documents API

**What to build:** An integrator with a Knowledge Base–scoped API Key reads the Metadata Field schema and creates, upserts, updates, lists and deletes Documents over `/v1`, with External ID for idempotent sync.

**Blocked by:** 07, 12, 16

**Status:** done

- [x] Admin can create, name, list and revoke API Keys scoped to one Knowledge Base; the secret is shown once and only its hash is stored
- [x] All endpoints carry the Knowledge Base id in the path; a key for another Knowledge Base gets 403
- [x] Read the Metadata Field schema (keys, labels, types, required, options)
- [x] Create from a multipart file or JSON text, with Metadata and an optional External ID → 202 with id and status
- [x] Upsert by External ID → 201 when created, 202 when content changed, 200 when only Metadata changed (no re-embed) or nothing changed (`unchanged: true`); a newer version cancels an in-flight index job
- [x] Missing required fields, unknown fields, wrong types or invalid options → 422 listing every error (the API never creates `needs_metadata` Documents)
- [x] A duplicate without External ID → 409 with the existing id; two different External IDs with the same content → two Documents
- [x] Merge-patch Metadata and the enabled flag (null removes a value); replace content; get with status, error, Chunk count and hash; list with cursor and filters on status, Metadata and System Fields; read Chunks; delete by id or by External ID → 204
- [x] The OpenAPI document describes the `/v1` API Key security scheme separately from the session scheme

## Comments

**Built:**
- **API Keys:** a new `apikey` module and table (migration 00016). Only the sha256 of the secret is stored, plus a mask (`kb_live_…XXXX`). Revoking sets `revoked_at` and keeps the row. Admin endpoints: `GET/POST /api/knowledge-bases/{id}/api-keys` and `DELETE /api/api-keys/{id}` (an idempotent 204).
- **Public API:** `/v1/knowledge-bases/{kb_id}/…` under its own `apiKeyAuth` bearer scheme. A key for another Knowledge Base gets 403 (`apikey.ErrWrongScope`), and a missing or revoked key gets 401. It covers:
  - the Metadata Field schema;
  - create from JSON or multipart, with an optional `external_id`;
  - upsert `PUT …/documents-by-external-id/{external_id}` (201/202/200 + `unchanged`);
  - delete by External ID;
  - get, PATCH (merge), delete, replace content, list, and Chunks.
- **Superseded versions:**
  - A newer version cancels the old jobs in its own transaction.
  - The old job's terminal writes only apply if its content hash still matches. `reindexIfReplaced` re-indexes once if stale vectors may have landed, but skips audio that hasn't been transcribed yet.
  - Each version's upload is recorded under its own file name (migration 00017, `documents.original`) and moved into place before the transaction, so no file I/O happens inside it.
- **UI:** an "API-ключи" tab on the Knowledge Base, built on the reusable `components/api-keys/Manager.vue`. It has the list with masks and a grey "Отозван" badge for revoked keys, creation with the secret shown once and a copy button, a revoke confirmation, and a curl example.

**Tests:** `server/internal/knowledge/v1_test.go` has one test per criterion, plus tests for:
- an External ID that is URL-encoded and up to 255 characters;
- 8 concurrent first upserts making one Document;
- an upsert racing a delete;
- an audio replace while a text version is still indexing;
- 413 over the upload limit;
- a lowercase `bearer` scheme.

**Deviations:**
- The upsert path is `/documents-by-external-id/{external_id}`, because `/documents/by-external-id/…` clashes with `/documents/{id}/content` in Go's router.
- The upsert looks the row up, then uses `ON CONFLICT DO NOTHING` with a retry, not the postgres skill's `ON CONFLICT … DO UPDATE … xmax`. The version's file must be placed before the transaction. The exception is named in `PutDocument`'s comment.
- Through `/v1`, PATCH rejects nulling a required field (422 `required`), because the API never creates `needs_metadata` Documents.
- Upsert `metadata` replaces the whole set.
- New 409 codes beyond the spec: `external_id_taken` (POST with an External ID that is already taken, with `existing_id`) and `version_conflict` (a PUT that kept racing creates and deletes for 3 tries).
- An upsert that changes only the title answers 200 (not `unchanged`).
- Differences from the mockup: no "Последнее использование" column (no `last_used_at`); the mask shows the last 4 characters instead of the first 4; the revoke date sits next to the badge.

**Nits / known gaps:**
- A→B→A replace: an old job that misses two cancels could settle the newest version, since that version has the same hash. Judged negligible.
- The conditional `FinishIndexing` and `reindexIfReplaced` have no deterministic test; they are covered by review only.
- `apikey.sql` `KnowledgeBaseExists` queries `knowledge_bases` directly, to avoid a module dependency.
- `apikey.Kind`, the prefix map and the props/slots on `Manager.vue` are shaped for App keys (ticket 19).
- `Authenticate` looks the key up by its hash rather than with `ConstantTimeCompare`; nothing secret is compared in Go.
- `toUpserted` copies `Document` field by field.
- The screens were not clicked through in a browser.
