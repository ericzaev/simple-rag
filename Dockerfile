# syntax=docker/dockerfile:1

# 1. The Nuxt SPA (skipped while web/ does not exist; the binary then embeds a placeholder).
FROM node:24-slim AS web
WORKDIR /src
COPY . .
RUN --mount=type=cache,target=/root/.npm \
    mkdir -p /out && if [ -f web/package.json ]; then \
      npm --prefix web ci && npm --prefix web run generate && cp -R web/.output/public/. /out/; \
    fi

# 2. The Go binary with the SPA embedded.
FROM golang:1.27-trixie AS build
WORKDIR /src/server
COPY server/ ./
COPY --from=web /out/ ./internal/spa/dist/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /rag-assistant ./cmd/server

# 3. Runtime: debian-slim for pdftotext (ADR 0006).
FROM debian:trixie-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends poppler-utils ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 app \
 && mkdir -p /data/files && chown app /data/files
COPY --from=build /rag-assistant /usr/local/bin/rag-assistant
USER app
EXPOSE 8080
ENTRYPOINT ["rag-assistant"]
