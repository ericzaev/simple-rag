# 18: Knowledge Base API Keys and public Documents API

**What to build:** An integrator with a Knowledge Base–scoped API Key reads the Metadata Field schema and creates, upserts, updates, lists and deletes Documents over `/v1`, with External ID for idempotent sync.

**Blocked by:** 07, 12, 16

**Status:** ready-for-agent

- [ ] Admin can create, name, list and revoke API Keys scoped to one Knowledge Base; the secret is shown once and only its hash is stored
- [ ] All endpoints carry the Knowledge Base id in the path; a key for another Knowledge Base gets 403
- [ ] Read the Metadata Field schema (keys, labels, types, required, options)
- [ ] Create from a multipart file or JSON text, with Metadata and an optional External ID → 202 with id and status
- [ ] Upsert by External ID → 201 when created, 202 when content changed, 200 when only Metadata changed (no re-embed) or nothing changed (`unchanged: true`); a newer version cancels an in-flight index job
- [ ] Missing required fields, unknown fields, wrong types or invalid options → 422 listing every error (the API never creates `needs_metadata` Documents)
- [ ] A duplicate without External ID → 409 with the existing id; two different External IDs with the same content → two Documents
- [ ] Merge-patch Metadata and the enabled flag (null removes a value); replace content; get with status, error, Chunk count and hash; list with cursor and filters on status, Metadata and System Fields; read Chunks; delete by id or by External ID → 204
- [ ] The OpenAPI document describes the `/v1` API Key security scheme separately from the session scheme
