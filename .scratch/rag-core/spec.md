# Spec: RAG core (Dify-like, Go + Nuxt 4 + Postgres + Qdrant)

Status: ready-for-agent

Vocabulary follows `GLOSSARY.md`. Respects ADRs 0001–0007 in `docs/adr/`.

## Problem Statement

The team runs Dify to answer questions from its own documents (traffic rules, contracts, internal regulations). It is too heavy for what they use: about ten containers, Python workers, a plugin system and a workflow engine they don't need. On a 4 CPU / 8 GB server it slows down badly at around 500 documents. They use only a small slice of it: upload documents, chat with an assistant that answers from them with sources, route questions by topic, and plug in OpenAI-compatible models (including Whisper-like speech-to-text). Integrations also need a clean API to push documents and their metadata from systems like a CRM, and to embed chat answers (images included) in their own frontends.

## Solution

A small self-hosted platform built from three components: one Go binary (API, background worker, and the embedded Nuxt SPA), Postgres and Qdrant. An optional Caddy handles TLS.

- **Admins** connect OpenAI-compatible Model Providers. They create Knowledge Bases, each with its own chunking settings, embedding Model and Metadata Field schema, and upload Documents: files, raw text or audio. They configure Apps: prompt, chat Model, Knowledge Bases, and optional Categories for Classification.
- **Members** chat with Published Apps in the browser, by text or voice. Answers stream in with citations and can include Images from the source Documents.
- **External systems** use scoped API Keys. They chat with an App on behalf of End Users and manage a Knowledge Base's Documents and Metadata, with upsert by External ID.
- Every answer comes from one fixed pipeline: optional speech-to-text, then Classification (Category, Metadata filters and Standalone Question in one LLM call), filter merge, per-Knowledge-Base vector retrieval merged by rank, then the answer. A Preview shows every step to the Admin.

## User Stories

### Instance, Users and access

1. As the first person to open a fresh instance, I want to create my login and become Admin, so that I can set the system up without a separate bootstrap tool.
2. As an Admin, I want to create Users and invite them with a role (Admin or Member), so that I control who can use the instance.
3. As an Admin, I want to change a User's role or deactivate them, so that access follows people's responsibilities.
4. As a User, I want to log in with email and password and stay logged in through a session, so that I don't re-enter credentials on every visit.
5. As a User, I want to log out, so that a shared computer doesn't keep my session.
6. As a Member, I want to see only Published Apps, so that I'm not confused by drafts.
7. As a Member, I want to be blocked from all admin screens and admin API endpoints, so that I cannot change the setup by accident.
8. As a User, I want the interface in Russian or English, Russian by default, so that I can work in my language.

### Model Providers and Models

9. As an Admin, I want to add a Model Provider with a name, base URL and API key, so that I can use OpenAI, vLLM, Ollama, LM Studio, LocalAI or any OpenAI-compatible endpoint.
10. As an Admin, I want to add several Model Providers, so that chat, embeddings and speech-to-text can come from different servers.
11. As an Admin, I want to register Models under a provider, each with exactly one type (chat, embedding or speech-to-text), so that every place that needs a model offers only the right ones.
12. As an Admin, I want to record each Model's capabilities (structured output support, streamed usage support, max input tokens and, for speech-to-text, a max file size), so that the system adapts to what the server can actually do.
13. As an Admin, I want to test a Model Provider connection, so that I find a wrong URL or key before Users do.
14. As an Admin, I want provider API keys to be shown only masked after I save them, so that nobody can read them off the screen.
15. As an Admin, I want provider API keys encrypted at rest with a master key from the environment, so that a database dump does not expose them.
16. As an Admin, I want to be prevented from deleting a Model that a Knowledge Base or App uses, so that nothing breaks silently.
17. As an operator, I want a command that re-encrypts provider keys under a new master key, so that I can rotate it.

### Knowledge Bases

18. As an Admin, I want to create a Knowledge Base with a name and an embedding Model, so that it can index Documents.
19. As an Admin, I want to set a Knowledge Base's chunk size, overlap and separator, so that chunking fits the material (for example one road sign per Chunk).
20. As an Admin, I want to be warned when the chunk size exceeds the embedding Model's max input tokens, so that Chunks are not silently truncated.
21. As an Admin, I want to set a score threshold per Knowledge Base, so that the cut-off matches that embedding Model's score range.
22. As an Admin, I want to change a Knowledge Base's embedding Model after confirming, and have it re-indexed in the background with visible progress, so that I can switch models without losing search during the change.
23. As an Admin, I want Documents added or changed during a re-index to stay searchable after the switch, so that no work is lost.
24. As an Admin, I want to use one Knowledge Base in several Apps, so that I don't duplicate documents.
25. As an Admin, I want to delete a Knowledge Base together with its Documents, Chunks, Images and vectors, so that nothing is left behind.

### Metadata Fields

26. As an Admin, I want to define Metadata Fields on a Knowledge Base, each with a key, label, type (text, number, date, select, multi-select, boolean) and a required flag, so that Documents carry structured facts.
27. As an Admin, I want a field's key to be immutable and latin while its label can be anything and can be changed, so that renaming never breaks API clients or filters.
28. As an Admin, I want select options to have an immutable key and a label I can change, so that renaming an option doesn't break stored values.
29. As an Admin, I want existing Documents to become "needs metadata" when I add a required field, so that I can see what to fill in.
30. As an Admin, I want deleting a field to delete its values, and changing a field's type to be impossible, so that stored Metadata always matches the schema.
31. As an Admin, I want schema changes to update search payloads without re-embedding, so that they are fast and cost nothing.
32. As an Admin, I want every Document to have System Fields (title, filename, created and updated dates, External ID) that I can filter by but not edit or redefine, so that common filters work everywhere.

### Documents (UI)

33. As an Admin, I want to upload txt, md, pdf, docx, html and csv files to a Knowledge Base, so that their text becomes searchable.
34. As an Admin, I want to upload audio (mp3, wav, m4a, ogg, webm) and have it turned into a Transcript, so that recordings become searchable.
35. As an Admin, I want to paste raw text as a Document with a title, so that I can add content that has no file.
36. As an Admin, I want to fill Metadata in the upload form, applied to all files I selected, so that a batch upload is labelled in one step.
37. As an Admin, I want to see each Document's status (queued, transcribing, indexing, ready, failed with a reason, needs metadata, disabled), so that I know what is searchable.
38. As an Admin, I want a scanned PDF with no text layer to fail with a clear reason, so that I know OCR is needed.
39. As an Admin, I want files over the upload limit (50 MB by default) and audio over the speech-to-text Model's limit (25 MB by default) rejected with a clear error, so that I understand why.
40. As an Admin, I want uploading the same file twice into the same Knowledge Base to be refused with a link to the existing Document, so that duplicates don't pollute answers.
41. As an Admin, I want to edit a Document's Metadata, so that I can fix labels.
42. As an Admin, I want to select several Documents and set one field's value for all of them, so that bulk relabelling is quick.
43. As an Admin, I want to filter the Document list by status (including needs metadata) and by Metadata, so that I can find what needs attention.
44. As an Admin, I want to view a Document's Chunks, and edit or disable an individual Chunk, so that I can fix bad extraction (an edited Chunk is re-embedded).
45. As an Admin, I want to enable or disable a whole Document, so that I can take it out of answers without deleting it.
46. As an Admin, I want to delete a Document, so that its Chunks, Images, file and vectors are removed.
47. As an Admin, I want to download a Document's original file, so that I can check the source.
48. As an Admin, I want Images in DOCX (both modern and legacy formats) and base64 images in md and html kept at their position in the text, so that answers can show them.
49. As an Admin, I want extracted text normalized (Unicode NFKC, Latin look-alike letters inside Cyrillic words replaced, repeated headers and footers removed), so that search works even on badly converted files.

### Documents (API)

50. As an integrator, I want an API Key scoped to a single Knowledge Base, so that my sync job can't touch other data.
51. As an integrator, I want to read a Knowledge Base's Metadata Field schema through the API, so that I know which keys, types and options to send.
52. As an integrator, I want to create a Document from a file (multipart) or from raw text (JSON), with Metadata and an optional External ID, and get back 202 with its id and status, so that I can push content.
53. As an integrator, I want to upsert a Document by External ID, so that re-running my sync never creates duplicates.
54. As an integrator, I want an upsert with unchanged content to return "unchanged" and skip re-indexing, and a change to Metadata only to skip re-embedding, so that frequent syncs are cheap.
55. As an integrator, I want a newer version sent while the previous one is still indexing to win, so that the latest content is what ends up indexed.
56. As an integrator, I want to update Metadata and the enabled flag with a merge patch (null removes a value), so that I can change one field without resending the rest.
57. As an integrator, I want to replace a Document's content, so that it is re-indexed.
58. As an integrator, I want to get a Document's status, error, Chunk count, Metadata and content hash, so that I can track processing.
59. As an integrator, I want to list Documents with cursor pagination and filters on status, Metadata and System Fields, so that I can reconcile against my system.
60. As an integrator, I want to read a Document's Chunks, so that I can check how it was split.
61. As an integrator, I want to delete a Document by id or by External ID, so that deletions in my system propagate.
62. As an integrator, I want a request with missing required fields, unknown fields, wrong types or invalid options rejected with 422 listing every error at once, so that I can fix my mapping in one pass.
63. As an integrator, I want a duplicate upload without an External ID to return 409 with the existing Document's id, so that I can link to it instead.
64. As an integrator, I want two different External IDs with identical content to be two Documents, so that the same attachment on two CRM records syncs without errors.
65. As an integrator, I want a 403 when my key belongs to a different Knowledge Base than the one in the URL, so that misconfiguration is obvious.

### Apps and Categories

66. As an Admin, I want to create an App with a name, system prompt, chat Model, temperature, max tokens, history window and top_k, so that I can shape the assistant.
67. As an Admin, I want to attach Knowledge Bases to an App, so that it answers from them.
68. As an Admin, I want to define Categories on an App, each with a name, a description, one or more of the App's Knowledge Bases and an optional static Metadata filter, so that questions are routed to the right material (for example "current contracts" as year ≥ 2024 and "archive" as year < 2024 on the same Knowledge Base).
69. As an Admin, I want to pick a separate, cheaper chat Model for Classification, so that routing costs little.
70. As an Admin, I want an App with no Categories to search all its Knowledge Bases directly, so that simple Apps need no setup.
71. As an Admin, I want to choose what happens when no Category fits (search all Knowledge Bases, or reply with a fixed text), so that off-topic questions are handled the way I want.
72. As an Admin, I want to set the reply text used when nothing is found, so that "no answer" is predictable and costs no LLM call.
73. As an Admin, I want to publish and unpublish an App, so that Members only see finished assistants.
74. As an Admin, I want to enable voice input on an App with a chosen speech-to-text Model, so that Users can speak their questions.

### Chat

75. As a User, I want to chat with a Published App and see the answer stream in, so that it feels responsive.
76. As a User, I want my Conversations kept and listed, so that I can come back to them.
77. As a User, I want follow-up questions ("and for 2023?") understood in context, so that I don't have to repeat myself.
78. As a User, I want citations with Document titles, Chunk text and Metadata, so that I can check where an answer came from.
79. As a User, I want relevant Images (such as the road sign being described) to appear inside the answer, so that visual content is answered visually.
80. As a User, I want to ask by voice (recorded in Chrome or Safari) and have it transcribed, so that I can ask hands-free.
81. As a User, I want an honest "not found" when the documents don't contain the answer, so that I'm not misled.
82. As a User, I want the App to say it cannot count or total across documents when I ask aggregate questions, so that it doesn't make up numbers.
83. As a User, I want to rate an answer thumbs up or down, so that Admins learn what works.
84. As a User, I want generation to stop when I close the tab, so that tokens aren't wasted (the partial answer is kept and marked as such).
85. As a User, I want answers in the language of my question, so that a Russian question gets a Russian answer.

### Chat API

86. As an integrator, I want an API Key scoped to a single App, so that my frontend backend can call only that assistant.
87. As an integrator, I want to send a question with an End User identifier and optional explicit Metadata filters, and receive an SSE stream, so that I can build my own chat UI.
88. As an integrator, I want the stream to end with an event that carries the message id, citations, Category, Standalone Question and token usage, so that I can render sources and keep metrics.
89. As an integrator, I want Image markers in answers turned into signed URLs that expire after an hour (plus the Image id), so that my web frontend can show images without exposing my API Key.
90. As an integrator, I want to list and continue Conversations for one End User only, so that End Users never see each other's history.
91. As an integrator, I want to submit Feedback for a Message, so that ratings from my UI reach the Admins.
92. As an integrator, I want to send audio for transcription through an App, so that my frontend can offer voice input too.

### Preview and logs

93. As an Admin, I want a Preview chat in the App editor that shows the Category, extracted filters, Standalone Question, retrieved Chunks with scores, a retry without filters if one happened, and timing, so that I can tune Categories and descriptions with evidence.
94. As an Admin, I want Preview conversations kept out of the logs, so that testing doesn't skew them.
95. As an Admin, I want to browse each App's Conversations, with question, answer, Category, filters, Standalone Question, Chunks, tokens, latency, Feedback and a no-context flag, so that I can see how the App performs.
96. As an Admin, I want classification parse failures and retries without filters recorded in the logs, so that I can spot a weak Classification Model.

### API Keys

97. As an Admin, I want to create, name, list and revoke API Keys for an App or for a Knowledge Base, with the secret shown only once, so that integrations get least-privilege access.

### Operations

98. As an operator, I want to run the whole thing with docker-compose (app, Postgres, Qdrant, and Caddy with automatic TLS as an optional profile), so that deployment is one command.
99. As an operator, I want database migrations to run when the binary starts, so that upgrades need no manual step.
100. As an operator, I want it to run comfortably on 2 CPU / 4 GB with models hosted elsewhere, so that it replaces the Dify box at lower cost.
101. As an operator, I want a nightly reconcile that removes vectors whose Postgres rows are gone, so that the two stores don't drift.
102. As an operator, I want backups to be a Postgres dump plus a copy of the files volume, so that restore is straightforward.

## Implementation Decisions

### Architecture
- One repository with the OpenAPI contract, the Go server, the Nuxt web app, the deployment files and the docs. The Go module and the single Nuxt package are siblings, and no JS workspace tooling is used.
- One Go process runs migrations at start, then serves the internal API, the public `/v1` API, the River worker and the embedded Nuxt SPA (ADR 0002, ADR 0003). The SPA has a fallback: every path outside the API prefixes returns the SPA index. Hashed assets are cached forever and the index is never cached.
- Nuxt 4 + Nuxt UI with `ssr: false`, built to static files and embedded in the Go binary at build time (ADR 0003). UI languages via Nuxt i18n (ru default, en).
- Postgres is the source of truth. Qdrant holds only vectors and the filter payload.
- Data access uses sqlc + pgx with hand-written SQL and no ORM (ADR 0005).
- The OpenAPI document is the source of truth. The Go server interfaces are generated with oapi-codegen and the TS types with openapi-typescript, and the web client uses openapi-fetch. The public API (API Key auth) and the internal API (session cookie auth) are separate security schemes in the same document.
- Runtime image is debian-slim with poppler-utils, because PDF text is extracted with pdftotext (ADR 0006). Uploaded originals and Images are stored on a local files volume, with metadata in Postgres.

### Modules (deep, behind small interfaces)
- **auth**: Users, roles, password hashing, sessions (httpOnly cookie). The first User becomes Admin. There is no self-registration, OAuth or SSO.
- **apikey**: API Keys with a scope of App or Knowledge Base. Only the hash is stored, and the secret is shown once.
- **provider**: Model Providers and Models plus one OpenAI-compatible client with four operations: streaming chat, structured or JSON chat, embeddings, transcription. Requests are cancelled through the request context. It is driven by capability flags. Provider keys are encrypted with AES-GCM under the master key, and there is a master-key rotation command.
- **extract**: file bytes in, normalized text with Image markers plus extracted Image blobs out. Formats are txt, md, pdf (pdftotext with a timeout), docx (DrawingML and VML images), html, csv. Normalization covers NFKC, Latin-homoglyph-in-Cyrillic replacement and repeated header/footer removal. Protections include a decompressed-size limit for zip-based formats and an error for PDFs with no text layer. This is a pure seam with no database access.
- **chunk**: recursive splitter driven by the Knowledge Base's settings. It never splits an Image marker, and Image markers are removed from the text that gets embedded. It stores a hash of each Chunk's normalized text.
- **knowledge**: Knowledge Bases, Metadata Field schema (key, label, type, required; select options as key and label), System Fields, Documents, External ID, Document Status, Chunks, Images. It validates Metadata (one 422 listing every error), applies merge-patch semantics, handles dedupe and upsert, and manages the schema-change lifecycle.
- **vector**: Qdrant access. Each Knowledge Base has one collection and is reached only through its alias (ADR 0004). It builds payload filters (range, match, full-text match for text fields, enabled flag) and handles alias swap and dual writes during a re-index.
- **jobs**: River workers for index document, re-index Knowledge Base, transcribe, sync payload, delete vectors and files, nightly reconcile. Each job type has its own timeout (transcription takes minutes). Jobs are idempotent and keyed by chunk id, and they are enqueued in the same transaction as the change that triggers them.
- **apps**: Apps, Categories (one or more of the App's Knowledge Bases plus an optional static filter), the Published flag, the no-Category and nothing-found behaviours, and the voice setting.
- **chat**: the fixed pipeline, plus Conversations, Messages, Feedback, logs and Preview tracing.
- **files**: streams originals and Images with `ServeContent` after an access check, and issues and verifies signed Image URLs (HMAC key derived from the master key with HKDF, 1-hour expiry).

### Chat pipeline (fixed; there is no workflow engine, per ADR 0001)
1. If the input is audio, the App's speech-to-text Model produces the question text.
2. Classification runs when the App has Categories or the Conversation has history. It is one call to the Classification Model with Category names and descriptions, the Metadata Field schemas (key, label, type, options) of the Knowledge Bases involved, the current date, the last N Messages and the question. It returns a Category, Metadata filter values and a Standalone Question. Output is validated against the schema: unknown Categories, unknown fields and invalid option keys are dropped, and an uncertain value means no filter. The model is asked to give text values in nominative form. If the Model lacks structured output, the step uses JSON mode with validation and one retry. If parsing still fails, the no-Category behaviour applies and the failure is logged.
3. Filter merge is an AND of the Category's static filter, the extracted filters, filters sent by the API caller, and enabled = true.
4. Retrieval embeds the Standalone Question once per distinct embedding Model involved. Each Knowledge Base is searched on its own with its own threshold, asking for top_k × 2 results. Returned chunk ids are checked against Postgres (dropping deleted or disabled ones), Chunks with the same text hash are collapsed into one (keeping the best score and listing every Document they appear in), the lists are merged across Knowledge Bases by rank (RRF), and the result is cut to top_k.
5. If the result is empty, retrieval runs again without the extracted filters, keeping the static and API filters, and the retry is logged. If that is still empty, the App's fixed reply is returned with no LLM call and the Message is flagged as having no context.
6. The answer comes from the App's chat Model. The context holds Chunks with Document titles, Metadata and Image markers. The instructions are: answer only from the context, cite as [n], copy an Image's marker when it is relevant, say so when the answer is not there, never count or total across documents, and answer in the question's language. The prompt ends with the User's original question, not the Standalone Question.
7. The answer streams over SSE as message deltas, followed by an end event with the message id, citations, Category, Standalone Question, retry flag and usage (when the Model supports streamed usage). Image markers not found among the retrieved Chunks' Images are removed. In the public API, markers are rewritten into signed URLs. If the client disconnects, the upstream request is cancelled and the partial answer is saved with a flag.
8. The Message is logged with the full trace. Preview returns the same trace inline and logs nothing.

### Public API contract (v1, API Key auth)
- Knowledge Base scope, with the Knowledge Base id in the path, checked against the key (403 on mismatch):
  - read the Metadata Field schema
  - create a Document (multipart file or JSON text, with Metadata and External ID) → 202
  - upsert by External ID → 201 created, 202 content changed, 200 Metadata-only update or unchanged
  - get a Document
  - list Documents (cursor, filters on status, Metadata and System Fields)
  - merge-patch Metadata and enabled
  - replace content
  - delete by id or by External ID → 204
  - list Chunks (read-only)
- Errors: 422 with every field error (required, unknown field, invalid type, invalid option, invalid date). 409 with the existing id on a duplicate upload without External ID. 413 over the size limit.
- App scope:
  - send a message (End User identifier, optional Conversation id, optional filters; SSE)
  - list and get Conversations and Messages for one End User
  - Feedback
  - transcribe audio
  - fetch an Image through its signed URL (the signature is the credential)
- There is no batch endpoint, no webhooks and no import by URL or crawling. Knowledge Base and schema management stays in the internal API only.

### Schema-level rules
- Postgres 18. Every table uses UUIDv7 primary keys from the built-in `uuidv7()`, and the API returns those UUIDs unprefixed. Only API Key secrets carry a prefix (`app_live_`, `kb_live_`).
- Document Metadata lives in one `jsonb` column with a GIN index (`jsonb_path_ops`), validated against the Knowledge Base schema in Go before writing. A merge-patch is a single jsonb operation. There are no per-field indexes in v1.
- The Document list search is `ILIKE` over the title and text Metadata fields (no pg_trgm in v1).
- A Document without External ID is unique on (Knowledge Base, content hash), where the hash is over file bytes or over the raw text. A Document with External ID is unique on (Knowledge Base, External ID).
- Metadata Field keys match `^[a-z][a-z0-9_]*$` and cannot collide with System Field keys. Select option keys are immutable.
- A Metadata change updates the vector payload without re-embedding. A content change re-indexes, and the latest version cancels any in-flight job.
- Document Status values: queued, transcribing (audio only), indexing, ready, failed (with reason), needs_metadata, disabled.
- Limits: 50 MB upload by default; a per-speech-to-text-Model file limit, 25 MB by default. Audio is never split in v1.

### Infrastructure
- docker-compose services: app, postgres, qdrant, and caddy (optional profile `tls`). Go enforces body-size limits and cache headers itself. Any proxy in front must not buffer SSE.
- Migrations use goose and run on start. Environment settings cover database URL, Qdrant URL, master key, files path and limits.
- Expected footprint for about 500 Documents (about 50k vectors) with models hosted elsewhere: around 1–1.5 GB RAM in total, so the target is 2 CPU / 4 GB.

## Testing Decisions

- Good tests exercise external behaviour through a seam and assert on what a client can observe: HTTP status codes, response bodies, SSE events, Document Status transitions, what retrieval returns. They never assert on internal function calls, SQL or Qdrant internals. A test should survive a refactor of everything behind the seam.
- **Seam 1: the whole Go binary over HTTP.** Each test suite starts the real binary against real Postgres and Qdrant (testcontainers) and a **fake OpenAI-compatible server**:
  - deterministic embeddings, for example from a hash of the words, so similar texts land near each other;
  - scripted chat responses, including Classification JSON;
  - a canned transcription;
  - switchable capability gaps: no structured output, no streamed usage.

  Tests drive the public `/v1` and internal APIs exactly as a client would and wait for jobs by polling Document Status. This seam covers:
  - auth and roles
  - API Key scoping (403)
  - provider key masking
  - upload, dedupe (409) and upsert outcomes (201/202/200 unchanged)
  - Metadata validation (422 with all errors), merge-patch, schema changes and needs_metadata
  - System Field filters
  - chunk editing and disabling
  - re-index with alias swap and writes in the middle
  - the chat pipeline: Category routing, static filter AND extracted filter, retry without filters, no-context fixed reply, RRF across two Knowledge Bases with different embedding Models, Chunk dedupe, Standalone Question on follow-ups, degraded Classification
  - Image markers (kept, invented ones removed, signed URL valid and expired)
  - SSE event shape
  - End User isolation, Feedback, Preview not logged
  - deletion cleaning up vectors and files, and the reconcile removing orphans
- **Seam 2: extract.** File bytes in, normalized text with Image markers and Image blobs out. It is tested on real fixture files. Primary fixture: `pdd-signs.docx` from the team's Dify corpus, which has about 380 images in both DrawingML and VML (349 + 49 references), inconsistent image and caption placement, and 136 occurrences of Latin `ĸ` in place of Cyrillic `к`. It also needs a text PDF, a scanned PDF (expected error), a PDF with repeated headers, html and md with base64 images, csv, and a zip bomb (expected error).
- The UI has no automated tests in v1. Type safety comes from the generated OpenAPI client.
- Prior art: none. The repo is empty, and the first tests set the pattern.

## Out of Scope

- Workflows, agents, tools, plugins, and native non-OpenAI SDKs (ADR 0001).
- Rerank and hybrid or BM25 search.
- Aggregate questions (counting or summing across Documents) and any text-to-SQL.
- OCR, video, splitting long audio (ffmpeg), Images from PDFs, vision captions for Images.
- LLM auto-extraction of Metadata from Document text, and Metadata import from CSV.
- Parent-child chunking.
- Import by URL and web crawling, webhooks, batch endpoints, Knowledge Base and schema management via the public API.
- Multi-tenancy and workspaces, per-App access lists, OAuth/SSO, self-registration.
- Embeddable widget and public share links.
- Text-to-speech.
- Billing, quotas, rate limits.
- S3 or object storage (local volume only).
- An SSRF proxy for Model Provider URLs. This is an accepted risk, because only Admins set them.
- UI automated tests.

## Further Notes

- UI mockups in a Clarity-like style live in `docs/design/` (see its README for a screen-to-ticket map), with the live canvas at https://claude.ai/artifact/Xx3HmD45RkT9uiPif3ANFT.
- Worked example (contracts): a Knowledge Base "Contracts" with fields counterparty (text), signed_at (date) and type (select), and an App with Categories "Current contracts" (static signed_at ≥ 2024-01-01), "Archive" (signed_at < 2024-01-01) and "Internal regulations". The question "какой срок оплаты в договорах с Ромашкой за 2024?" classifies to Current contracts, with filters counterparty ~ "Ромашка" and signed_at within 2024. The follow-up "а за 2023?" reclassifies to Archive with a Standalone Question that names Ромашка and 2023. This makes a good end-to-end test scenario.
- Worked example (images): for `pdd-signs.docx`, an Admin sets chunking to a paragraph separator and about 100 tokens, so one Chunk holds one or two signs together with their Image markers. Asking about sign 1.13 should answer with its Image inline.
- Known risks to watch during implementation:
  - Qdrant full-text match has no Russian morphology (check whether the deployed version supports stemming).
  - Classification hallucinations are contained by schema validation.
  - Prompt injection inside Documents is limited by having no tools.
  - Losing the master key makes provider keys unrecoverable, so document it prominently.
- Ollama does not serve transcription. Deployments with local models need a separate Whisper-compatible server.
