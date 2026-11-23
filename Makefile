# Targets: gen, build, test, dev. Values from .env (see .env.example) are picked up when present.
-include .env
export

BIN := bin/rag-assistant

.PHONY: gen web build test dev

# Regenerate Go server interfaces and sqlc code (and TS types once web/ exists).
gen:
	cd server && go tool oapi-codegen -config oapi-codegen.yaml ../api/openapi.yaml
	cd server && go tool sqlc generate
	@if [ -f web/package.json ]; then npx --prefix web openapi-typescript api/openapi.yaml -o web/app/types/api.d.ts; fi

# Build the SPA into the embed dir; without web/ the binary embeds a placeholder index.
web:
	find server/internal/spa/dist -mindepth 1 ! -name .gitkeep -delete
	@if [ -f web/package.json ]; then \
		npm --prefix web ci && npm --prefix web run generate && cp -R web/.output/public/. server/internal/spa/dist/; \
	else echo "web/ not present: embedding the placeholder index"; fi

# One binary with the SPA embedded.
build: web
	cd server && CGO_ENABLED=0 go build -trimpath -o ../$(BIN) ./cmd/server

test:
	cd server && go test -count=1 ./... # the tests exec a freshly built binary, which the test cache cannot see

# Postgres and Qdrant in docker, the Go server on :8080, and the Nuxt dev server when web/ exists.
dev:
	docker compose up -d --wait postgres qdrant
	trap 'kill 0' EXIT; \
	(cd server && \
		DATABASE_URL="postgres://rag:$${POSTGRES_PASSWORD:-rag}@localhost:5432/rag?sslmode=disable" \
		QDRANT_URL=http://localhost:6333 \
		go run ./cmd/server) & \
	if [ -f web/package.json ]; then npm --prefix web run dev; fi; \
	wait
