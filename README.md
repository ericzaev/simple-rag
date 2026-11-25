# rag-assistant

A self-hosted platform for building chat assistants that answer from an organization's own
documents. Think of the RAG core of Dify, without workflows, agents or plugins
([ADR 0001](docs/adr/0001-scope-no-workflows-agents-plugins.md)). Every model (chat, embeddings,
speech-to-text) is reached through one OpenAI-compatible API, so anything behind such a gateway works.

It ships as one Go binary (API, background worker and the web UI), Postgres and Qdrant, run with
docker compose. Caddy in front for automatic HTTPS is optional.

## Features

- **Knowledge Bases** of Documents: upload `txt`, `md`, `html`, `csv`, `docx`, `pdf` or audio
  (`mp3`, `wav`, `m4a`, `ogg`, `webm`, transcribed by a speech-to-text Model), or post raw text.
  Each Knowledge Base has its own embedding Model, chunking settings and score threshold, and its
  embedding Model can be changed with a background re-index while search keeps working.
- **Document lifecycle**: queued → indexing → ready, with enable/disable, Chunk editing, delete
  and a nightly reconcile between Postgres and Qdrant.
- **Images** from DOCX and md/html stay at their place in the text, PDF images at the end of
  their page, and the chat Model can show them inside an answer ([ADR 0007](docs/adr/0007-image-markers-in-chunk-text.md)).
- **Metadata Fields** per Knowledge Base, with Metadata filters on Documents and in chat.
- **Apps**: a prompt, a chat Model and the Knowledge Bases it answers from. Optional Categories
  classify a question to pick which Knowledge Bases to search; follow-ups are rewritten into a
  standalone question. Results across Knowledge Bases are merged with RRF.
- **Chat** with streamed answers (SSE), citations, voice input, optional Suggested Questions
  (up to 3 questions offered under an answer), feedback and conversation logs with a retrieval trace. Admins preview an App while editing it; Members chat with Published Apps.
- **Users and roles**: Admins set everything up, Members only chat. Provider API keys are
  encrypted at rest under `MASTER_KEY`.
- **Public API** (`/v1`) with scoped API Keys: manage a Knowledge Base's Documents from another
  system, or embed an App's chat in your own frontend.
- UI in English and Russian.

Domain terms (Knowledge Base, Document, Chunk, App, Category, …) are defined in
[GLOSSARY.md](GLOSSARY.md).

## Architecture

```
browser / API client
        │
   [Caddy, optional TLS]
        │
  rag-assistant (Go)  ── Nuxt SPA embedded, served on the same origin
   │   │      │
   │   │      └── OpenAI-compatible provider(s): chat, embeddings, speech-to-text
   │   └── Qdrant: one collection per Knowledge Base, behind an alias
   └── Postgres: source of truth + River job queue
```

- **Server**: Go, stdlib `net/http`, handlers generated from [`api/openapi.yaml`](api/openapi.yaml)
  by oapi-codegen, SQL via sqlc + pgx, background jobs on River (Postgres, no Redis).
- **Web**: Nuxt 4 + Nuxt UI, built as a static SPA and embedded in the binary.
- **Extraction**: pure Go for DOCX/HTML/CSV, poppler's `pdftotext` and `pdfimages` for PDF.

The reasons behind each choice are in [`docs/adr/`](docs/adr/).

## Quick start

```sh
cp .env.example .env
# set MASTER_KEY in .env: openssl rand -base64 32
docker compose up -d
```

Open `http://localhost:8080`. The first visit creates the first Admin. Then:

1. **Model Providers**: add an OpenAI-compatible provider and its Models (a chat Model and an
   embedding Model at least; a speech-to-text Model for audio and voice input).
2. **Knowledge Bases**: create one and upload Documents.
3. **Apps**: create an App, attach the Knowledge Base, try it in Preview, then publish it.

## Deployment

### Run without a proxy

As in [Quick start](#quick-start): the app listens on `http://<host>:8080` (`APP_PORT`).
Over plain HTTP keep `COOKIE_SECURE=false`; anything beyond a trusted network should get TLS.

### Run with Caddy (automatic HTTPS)

1. Point the domain's DNS at the host and open ports 80 and 443.
2. In `.env` set:
   ```sh
   DOMAIN=rag.example.com
   ACME_EMAIL=you@example.com     # optional ACME account contact
   COOKIE_SECURE=true
   APP_PORT=127.0.0.1:8080        # see below
   ```
3. `docker compose --profile tls up -d`

The app's own port stays open over plain HTTP alongside Caddy unless you set
`APP_PORT=127.0.0.1:8080`.

Caddy gets and renews the Let's Encrypt certificate (kept in the `caddy_data` volume) and
redirects HTTP to HTTPS. To try it out locally, `DOMAIN=localhost` serves a certificate from
Caddy's own CA instead (`curl -k https://localhost`). The `Caddyfile` is in the repo root.

### Behind an existing nginx or Traefik

The app enforces its own limits, so the proxy must not be stricter. It needs:

- **No response buffering**, or chat answers (SSE, `text/event-stream`) arrive all at once.
- **A body limit above `MAX_UPLOAD_BYTES`** (50 MiB by default; the app accepts it plus 1 MiB
  of multipart framing).
- **Timeouts of a few minutes** for reading the request and the response: an upload may take up
  to the app's own 5-minute request read limit, and an answer streams for as long as the model
  writes.

nginx:

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header Connection "";
    proxy_buffering off;            # SSE; the app also sends X-Accel-Buffering: no
    proxy_request_buffering off;    # stream uploads to the app instead of spooling them
    client_max_body_size 60m;       # above MAX_UPLOAD_BYTES
    proxy_read_timeout 300s;
    proxy_send_timeout 300s;
}
```

Traefik streams `text/event-stream` and has no body limit by default; don't attach the
`buffering` middleware to the app's router. Traefik v3 cuts request reads at 60 s, so raise it
on the entrypoint, e.g. `--entrypoints.websecure.transport.respondingTimeouts.readTimeout=300s`.

Either way set `COOKIE_SECURE=true` once the app is served over HTTPS.

## Configuration

All settings are environment variables, read from `.env` by docker compose and `make dev`.
[`.env.example`](.env.example) documents each one. Only `MASTER_KEY` is required.

| Variable | Default | Purpose |
|---|---|---|
| `MASTER_KEY` | — | 32 random bytes, base64. Encrypts provider API keys and signs image URLs |
| `POSTGRES_PASSWORD` | `rag` | Password of the bundled Postgres |
| `APP_PORT` | `8080` | Host port of the app (`127.0.0.1:8080` behind a proxy) |
| `COOKIE_SECURE` | `false` | `true` once served over HTTPS |
| `DOMAIN`, `ACME_EMAIL` | `localhost` | Caddy front only |
| `MAX_UPLOAD_BYTES` | 50 MiB | Largest uploaded file |
| `MAX_UNZIPPED_BYTES` | 256 MiB | Zip-bomb guard for DOCX |
| `MAX_EXTRACTED_TEXT_BYTES` | 64 MiB | Most text one file may yield |
| `PDFTOTEXT_TIMEOUT` | `2m` | Time limit for one PDF, its text and images together |
| `PDFTOTEXT_MAX_MEMORY_BYTES` | 1 GiB | Memory limit for `pdftotext` and `pdfimages` (Linux) |
| `TRANSCRIBE_TIMEOUT` | `30m` | Time limit for one audio Document |
| `TIMEZONE` | `UTC` | IANA zone of "today" for Classification |

To rotate `MASTER_KEY`, stop the app and run:

```sh
docker compose run --rm -e OLD_MASTER_KEY=… -e NEW_MASTER_KEY=… app rotate-master-key
```

then set `MASTER_KEY` to the new value and start the app again.

## Public API

The full contract is [`api/openapi.yaml`](api/openapi.yaml). The built-in UI uses `/api` with a
session cookie; integrations use `/v1` with an API Key an Admin creates:

- a **Knowledge Base key** (`kb_live_…`) works only on `/v1/knowledge-bases/{kb_id}/…`:
  create, update (by id or External ID), read and delete Documents;
- an **App key** (`app_live_…`) works only on `/v1/apps/{app_id}/…`: send messages, list
  conversations, leave feedback, transcribe audio.

Ask an App a question and stream the answer:

```sh
curl -N https://rag.example.com/v1/apps/$APP_ID/messages \
  -H "Authorization: Bearer $APP_KEY" \
  -H "Content-Type: application/json" \
  -d '{"end_user": "user-42", "question": "What is our vacation policy?"}'
```

The response is an SSE stream: `start`, `message` pieces, then `message_end` (with citations,
images and usage) or `error`. When the App offers Suggested Questions, a `suggestions` event
may follow `message_end`, so read until the stream closes. Pass the returned `conversation_id` to continue the conversation.

## Development

Requirements: Go 1.27+, Node 24+, Docker, and poppler-utils (`pdftotext`, `pdfimages`, `pdfinfo`) for PDF uploads.

```sh
make dev     # Postgres + Qdrant in docker, Go server on :8080, Nuxt dev server
make gen     # regenerate Go server code (oapi-codegen, sqlc) and TS types from the contract
make test    # Go tests
make build   # bin/rag-assistant with the SPA embedded
```

The API is contract-first: change `api/openapi.yaml` or `server/queries/*.sql`, then `make gen`.
Migrations live in `server/migrations/`.

```
api/          OpenAPI contract
server/       Go server: cmd/server, internal/*, migrations, queries
web/          Nuxt 4 SPA (i18n in web/i18n/locales)
docs/adr/     architecture decisions
docs/design/  UI mockups
GLOSSARY.md   domain language
```
