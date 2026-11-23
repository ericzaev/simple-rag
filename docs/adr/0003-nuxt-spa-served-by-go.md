# Nuxt runs as an SPA served by the Go binary

The Nuxt 4 + Nuxt UI frontend is built with `ssr: false`, and the Go server serves the built static files on the same origin as the API. There is no separate Nuxt/Nitro server. The admin UI and chat UI gain nothing from SSR. Serving from one origin lets httpOnly session cookies work without CORS, and the whole app deploys as one binary or container. If a public SEO-facing page is ever needed, it should not move the admin UI to SSR.

## Consequences

- Go also serves the original Document files, through `http.ServeContent` and only after checking auth. A proxy must never serve the files volume directly, because that would skip access control.
- A reverse proxy is only for TLS. Caddy ships as an optional `docker-compose` service (profile `tls`) because it handles certificates automatically, does not buffer SSE, and has no default limit on request body size. Go enforces the upload limit itself. If an existing nginx or Traefik is used instead, response buffering must be turned off for SSE and its body-size limit raised.
