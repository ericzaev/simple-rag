---
name: go
description: Go conventions for this repo's server. Load before writing or reviewing Go code: modules, errors, logging, config, SSE, jobs, tests.
---

These are conventions this repo adds on top of ordinary idiomatic Go. Stack choices live in `docs/adr/` (0002, 0005, 0006, 0008); this file covers how to write code inside them.

## Layout and modules

- `server/cmd/server` holds only wiring: read config, open pools, build modules, start HTTP and the River worker. All other code lives in `server/internal/<module>`, using the module names from the spec (auth, apikey, provider, extract, chunk, knowledge, vector, jobs, apps, chat, files).
- Every module is **deep**: a small exported surface (a constructor taking its dependencies, plus a few methods), with everything else unexported. Other modules call that surface and nothing below it.
- Wiring is constructor injection, and there is no package-level mutable state. Interfaces are declared by the consumer, only where a test needs a second implementation. Model calls are faked at the HTTP level, so few interfaces are needed.
- `httpapi` is the only package that knows HTTP. Handlers translate the generated request types, call one module method and translate the result. Business rules stay in the modules.

## Errors

- Wrap with `fmt.Errorf("doing X: %w", err)`. Domain failures are typed errors in their module (`knowledge.ErrDuplicate{ExistingID}`, `knowledge.ValidationError{Fields}`, `apikey.ErrWrongScope`).
- One function in `httpapi` maps them to responses. 422 is `{"errors":[{"field","code",…}]}` with every field error at once. All other errors are `{"error":{"code","message"}}`, plus `existing_id` on 409. Handlers never pick status codes ad hoc.
- An unexpected error becomes a 500 with the request id in the body. Log the details and never return them to the client.

## Context, logging, config

- `ctx` is the first parameter of anything that does I/O, and it flows from `r.Context()` down to every pgx, Qdrant and model call, so a client disconnect cancels upstream work.
- Log with `log/slog` JSON through the logger the request-id middleware puts in `ctx`. Never log provider API keys, API Key secrets or Document text.
- Config is read from env in one `config` struct in `cmd/server` (stdlib `os.LookupEnv`, failing fast on missing required values). No config library.

## Gotchas this codebase hits

- **SSE**: set `Content-Type: text/event-stream`, then write each event and call `http.NewResponseController(w).Flush()`. The strict server returns whole responses, so streaming endpoints use a custom response type that writes to `w` (ADR 0008). Stop as soon as `ctx.Done()` fires, and save the partial answer.
- **Uploads**: wrap the body in `http.MaxBytesReader` before parsing multipart. Hash the bytes while streaming them to disk; don't buffer whole files in memory.
- **pdftotext and other subprocesses**: `exec.CommandContext` with its own timeout. Treat non-zero exit or empty output as a Document failure with a reason, not a crash.
- **River**: enqueue with `InsertTx` inside the transaction that made the change. Give every job kind an explicit `Timeout` (transcription takes minutes, and the default is 1 minute), and make jobs idempotent, upserting by chunk id.
- **Secrets**: AES-GCM with a random nonce stored next to the ciphertext. HKDF derives sub-keys from `MASTER_KEY` (one for provider keys, one for image URL signatures). Compare secrets with `subtle.ConstantTimeCompare`.

## Tests

- Tests run through the HTTP seam with `testcontainers-go`: one Postgres container and one Qdrant container per package (start them in `TestMain`). Each test gets its own database, cloned from a migrated template database (`CREATE DATABASE … TEMPLATE`), so tests can run with `t.Parallel()`.
- The fake OpenAI-compatible server and the helpers (`newApp(t)`, `eventually(t, cond)` for polling Document Status, an SSE reader) live in `internal/testkit`. Extend them; don't fork them per package.
- Extraction is tested at its own seam with table tests over fixtures in `server/internal/extract/testdata/` (including `pdd-signs.docx`).
- Name tests after behaviour (`TestUpsertByExternalID_UnchangedContentSkipsReindex`), never after a function.
