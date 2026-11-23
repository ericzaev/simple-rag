# rag-assistant

A self-hosted RAG platform: one Go binary (API, background worker and the web UI), Postgres and
Qdrant, run with docker compose. Caddy in front for automatic HTTPS is optional.

## Run without a proxy

```sh
cp .env.example .env
# set MASTER_KEY in .env: openssl rand -base64 32
docker compose up -d
```

The app listens on `http://<host>:8080` (`APP_PORT`). The first visit creates the first Admin.
Over plain HTTP keep `COOKIE_SECURE=false`; anything beyond a trusted network should get TLS.

## Run with Caddy (automatic HTTPS)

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

## Behind an existing nginx or Traefik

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
