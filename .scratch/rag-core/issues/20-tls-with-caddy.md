# 20: TLS deployment with Caddy

**What to build:** An operator enables automatic HTTPS by turning on the `tls` profile in docker-compose. Streaming and large uploads keep working behind it.

**Blocked by:** 01

**Status:** done

- [x] The compose file has an optional caddy service under profile `tls`, with a minimal Caddyfile pointing at the app
- [x] Through Caddy, SSE answers stream token by token without buffering
- [x] A 50 MB upload succeeds through Caddy
- [x] The README documents running without a proxy, with Caddy, and the settings needed behind an existing nginx or Traefik (no SSE buffering, raised body size)

## Comments

**Built:**
- `Caddyfile`: `{$DOMAIN}` → `reverse_proxy app:8080`, with `flush_interval -1` and an upstream keepalive of 90s, which is below the app's 2-minute idle timeout. The ACME email is optional.
- A `caddy:2.11` service under profile `tls` in `compose.yaml`, with `caddy_data`/`caddy_config` volumes.
- `DOMAIN=localhost` (Caddy's local CA) shipped in `.env.example`.
- A new operator `README.md` covering:
  - running without a proxy;
  - running with Caddy;
  - nginx settings: `proxy_buffering off`, `proxy_request_buffering off`, `client_max_body_size 60m`, 300s timeouts;
  - Traefik settings: no `buffering` middleware, entrypoint `readTimeout` raised above v3's 60s.

**Verified** on Docker with the full stack behind Caddy, using `DOMAIN=localhost`:
- **SSE:** events arrived about 0.5 s apart, at the fake model's pace, over both HTTP/2 and HTTP/1.1.
- **Uploads:** a 52,428,800-byte upload returned 202 with a matching sha256, and one byte more returned the app's own 413.
- **Startup:** with an empty `ACME_EMAIL`, Caddy starts without restarts.
- **Config:** `caddy validate` and `caddy adapt` pass with the email both unset and set.

**Not verified:**
- Real Let's Encrypt issuance, which needs a public domain.
- The nginx and Traefik snippets, which were written from the documented defaults.

**Nits / known gaps:**
- The app's 5-minute `ReadTimeout` covers the whole body, so a 50 MiB upload needs at least about 1.5 Mbit/s. This is documented in the README and left unchanged.
- With the tls profile, the app's port stays open over plain HTTP unless `APP_PORT=127.0.0.1:8080` is set. This is documented and left unchanged.
