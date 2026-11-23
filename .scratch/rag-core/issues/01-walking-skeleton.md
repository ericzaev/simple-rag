# 01: Walking skeleton: first Admin and login

**What to build:** Running `docker compose up` on an empty machine brings up the app, Postgres and Qdrant. The first visitor creates their login and becomes Admin. Users can log in and out with an httpOnly session cookie and land on an empty admin shell, in Russian by default with English available. This ticket also sets up everything later tickets build on: the monorepo layout (OpenAPI contract, Go server, Nuxt app), code generation from OpenAPI (oapi-codegen for Go, openapi-typescript + openapi-fetch for web), sqlc + pgx, goose migrations run on start, the River worker in the same process, the Nuxt SPA built with `ssr: false` and embedded in the binary with SPA fallback and correct cache headers (ADR 0003), and the test harness: the whole binary over HTTP against Postgres and Qdrant in testcontainers, with a fake OpenAI-compatible server.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] `docker compose up` starts app, postgres and qdrant; the app runs migrations and serves the SPA and API on one origin
- [ ] On a fresh instance the first User created becomes Admin; afterwards the bootstrap endpoint refuses
- [ ] Login sets an httpOnly session cookie; logout clears it; protected internal endpoints return 401 without a session
- [ ] Paths outside the API prefixes return the SPA index; hashed assets are cached forever and the index is never cached
- [ ] UI renders in ru by default with an en switch
- [ ] `make gen` regenerates Go server interfaces and TS types from the OpenAPI document; `make build` produces one binary with the SPA embedded
- [ ] The test harness boots the real binary against containerized Postgres and Qdrant plus a fake OpenAI-compatible server (deterministic embeddings, scripted chat, canned transcription, switchable capability gaps), and the first tests cover bootstrap and login
- [ ] A River job can be enqueued and processed in the same process (smoke test)
