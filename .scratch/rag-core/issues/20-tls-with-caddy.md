# 20: TLS deployment with Caddy

**What to build:** An operator enables automatic HTTPS by turning on the `tls` profile in docker-compose. Streaming and large uploads keep working behind it.

**Blocked by:** 01

**Status:** ready-for-agent

- [ ] The compose file has an optional caddy service under profile `tls`, with a minimal Caddyfile pointing at the app
- [ ] Through Caddy, SSE answers stream token by token without buffering
- [ ] A 50 MB upload succeeds through Caddy
- [ ] The README documents running without a proxy, with Caddy, and the settings needed behind an existing nginx or Traefik (no SSE buffering, raised body size)
