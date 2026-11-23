# 12: Metadata Fields and Document Metadata

**What to build:** An Admin defines a Knowledge Base's Metadata Field schema, fills Metadata on Documents (one at a time or in bulk), and sees Documents that need metadata. Metadata appears in chat context and citations. Every Document also has read-only System Fields.

**Blocked by:** 04

**Status:** ready-for-agent

- [ ] A Metadata Field has an immutable latin key (`^[a-z][a-z0-9_]*$`), a label that can change, a type (text, number, date, select, multi-select, boolean) and a required flag; select options have an immutable key and a changeable label
- [ ] Keys cannot collide with System Field keys (title, filename, created_at, updated_at, external_id)
- [ ] Metadata is validated against the schema with every error reported at once (required, unknown field, wrong type, invalid option, invalid date)
- [ ] A Document missing required values gets status `needs_metadata` and is not indexed until they are filled
- [ ] Adding a required field moves existing Documents to `needs_metadata`; deleting a field deletes its values; changing a field's type is refused
- [ ] Metadata and schema changes update the Qdrant payload through a sync job without re-embedding (verified: no embedding calls on the fake server)
- [ ] Admin can filter the Document list by status, Metadata and System Fields, and set one field's value on several selected Documents
- [ ] The upload form shows the schema fields and applies them to every selected file
- [ ] Chunk context sent to the chat Model and citations include the Document's Metadata

## Comments

- From 04: Qdrant payloads carry `kb_id`, `document_id`, `chunk_id` and `enabled`, and there are no payload indexes yet. Add indexes for the filterable fields here, or in 15.
