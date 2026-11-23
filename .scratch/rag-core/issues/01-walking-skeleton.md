# 01: Walking skeleton: first Admin and login

**What to build:** Running `docker compose up` on an empty machine brings up the app, Postgres and Qdrant. The first visitor creates their login and becomes Admin. Users can log in and out with an httpOnly session cookie and land on an empty admin shell, in Russian by default with English available. This ticket also sets up everything later tickets build on: the monorepo layout (OpenAPI contract, Go server, Nuxt app), code generation from OpenAPI (oapi-codegen for Go, openapi-typescript + openapi-fetch for web), sqlc + pgx, goose migrations run on start, the River worker in the same process, the Nuxt SPA built with `ssr: false` and embedded in the binary with SPA fallback and correct cache headers (ADR 0003), and the test harness: the whole binary over HTTP against Postgres and Qdrant in testcontainers, with a fake OpenAI-compatible server.

**Blocked by:** None (can start immediately)

**Status:** done

- [x] `docker compose up` starts app, postgres and qdrant; the app runs migrations and serves the SPA and API on one origin
- [x] On a fresh instance the first User created becomes Admin; afterwards the bootstrap endpoint refuses
- [x] Login sets an httpOnly session cookie; logout clears it; protected internal endpoints return 401 without a session
- [x] Paths outside the API prefixes return the SPA index; hashed assets are cached forever and the index is never cached
- [x] UI renders in ru by default with an en switch
- [x] `make gen` regenerates Go server interfaces and TS types from the OpenAPI document; `make build` produces one binary with the SPA embedded
- [x] The test harness boots the real binary against containerized Postgres and Qdrant plus a fake OpenAI-compatible server (deterministic embeddings, scripted chat, canned transcription, switchable capability gaps), and the first tests cover bootstrap and login
- [x] A River job can be enqueued and processed in the same process (smoke test)

## Comments

**Built.** Go server (stdlib net/http and an oapi-codegen strict server; the `/api` chain is findRoute → requireSession → limitBody → validate). Setup, login, logout and `/api/auth/me` with the `rag_session` cookie. Goose and River migrations run on start, plus a daily job that purges sessions. The SPA is embedded with a placeholder fallback. The Nuxt 4 + Nuxt UI app has the Clarity theme, ru/en, first-run and login screens, and an empty admin shell. Make targets: `gen`, `build`, `test`, `dev`. There is a compose file and a multi-stage Dockerfile on debian-slim with poppler.

**Tests.**
- `internal/auth`: setup, concurrent setup, a session failure leaving the instance unclaimed, login, logout, 401.
- `httpapi`: auth before validation, SPA cache headers.
- `cmd/server`: routing, SIGTERM letting a running job finish.
- `jobs`: River smoke test.
- `testkit`: the fake OpenAI server.
- The UI was checked by hand in headless Chrome against the real binary.

**Deviations.**
- The goose CLI is not pinned; goose runs as a library.
- Spec validation uses kin-openapi `openapi3filter` directly instead of nethttp-middleware.
- The placeholder SPA lives outside the embed dir.
- Passwords use bcrypt over a sha256 prehash.
- On phone widths the sidebar becomes a slide-over rather than stacking.
- The Caddy `tls` profile is deferred to ticket 20.
- `zod` is used for client-side form validation.

**Nits to pick up later.**
- The info alert text uses clarity-900 instead of the uiux `#004A70`.
- HTTP shutdown and River's Stop share one 13s deadline.
- On a network failure, login/setup/logout leave unhandled rejections in the console.
- Error codes are plain strings; they could be an enum in openapi.yaml.
- Cookie helpers are duplicated in `httpapi/auth.go`, and there is a duplicated request block in `auth_test.go`.
- `useApi.ts` holds three concerns.
- The dev proxy hangs when the Go server is down.
- `jobs_test` asserts with raw SQL.
