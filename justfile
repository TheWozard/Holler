set dotenv-load
set shell := ["bash", "-euo", "pipefail", "-c"]

dev_compose := "docker compose -f docker-compose.yml -f compose.dev.yml"
# Where holler runs in dev mode. .env's HOLLER_PUBLIC_URL is for the full stack.
dev_url := "http://localhost:8080"

# List recipes
default:
    @just --list

# Create .env with fresh development keys (refuses to overwrite)
keys:
    scripts/keys.sh .env

# Seeding may write Holler's client to .env, so holler's line reloads it.
# Run Redis, Centrifugo, Pocket ID, holler (dev mode) and Vite; open http://localhost:8080
dev: _require-env _pocket-id-key
    HOLLER_DEV_PUBLIC_URL={{dev_url}} {{dev_compose}} up -d --wait redis centrifugo pocket-id
    COMPOSE="{{dev_compose}}" scripts/seed-pocket-id.sh seed http://localhost:1411
    @echo "Holler dev is starting: open {{dev_url}} (sign in with a link from \`just login admin\`)"
    set -a; . ./.env; set +a; \
      trap 'kill 0' EXIT; \
      (cd web && npm run dev) & \
      (cd server && HOLLER_DEV=true HOLLER_PUBLIC_URL={{dev_url}} HOLLER_ADDR=127.0.0.1:8080 \
        HOLLER_CENTRIFUGO_API_URL=http://127.0.0.1:9000 \
        OIDC_ISSUER_URL="${OIDC_CLIENT_ID:+http://localhost:1411}" OIDC_INTERNAL_URL= \
        go run .) & \
      wait

# Stop the development containers
dev-down:
    {{dev_compose}} down

# Run every test that needs no running services
test: test-go test-web check test-scripts

# Go tests, with the race detector
test-go:
    cd server && go test -race ./...

# Web unit tests
test-web:
    cd web && npm test

# Type checks for the web app
check:
    cd web && npm run check

# Integration tests: two copies of holler and Centrifugo, and Redis, in Docker.
# Go tests for Centrifugo's config, then the web transport contract tests.
test-centrifugo *args: _require-env
    scripts/test-centrifugo.sh {{args}}

# Stop the integration test containers
test-centrifugo-down:
    scripts/test-centrifugo.sh --down

# Edge proxy tests: the whole stack with two copies of holler and Centrifugo
# (EDGE_LONG=1 adds the 10-minute idle WebSocket test)
test-edge *args: _require-env
    scripts/test-edge.sh {{args}}

# Stop the edge test containers
test-edge-down:
    scripts/test-edge.sh --down

# Lint and format checks
lint:
    test -z "$(cd server && gofmt -l .)" || { echo "gofmt needed:"; cd server && gofmt -l .; exit 1; }
    cd server && go vet ./... && go vet -tags integration ./integration/... && go vet -tags edge ./edge/...

# Tests for the repo's own scripts
test-scripts:
    scripts/check-image-pins.test.sh

# Fail if any image isn't pinned to an exact version
check-images:
    scripts/check-image-pins.sh docker-compose.yml compose.dev.yml Dockerfile

# Build the web app and the holler binary with it embedded
build:
    cd web && npm run build
    find server/internal/web/dist -mindepth 1 ! -name .gitkeep -delete
    cp -R web/dist/. server/internal/web/dist/
    cd server && CGO_ENABLED=0 go build -trimpath -o ../bin/holler .

# Locally, this also creates test accounts in Pocket ID (see `just login`).
# Start the whole system as deployed, and wait until every container is healthy
up *args: _require-env _pocket-id-key
    docker compose up -d --build --wait {{args}}
    scripts/seed-pocket-id.sh seed "$POCKET_ID_URL"
    @echo "Holler is up: open https://${HOLLER_SITE_ADDRESS:-localhost}:${HOLLER_HTTPS_PORT:-8443} (run \`just local-ca\` once to trust its certificate)"

# Test accounts come from `just up` or `just dev`. The link works once, for an hour.
# Print a one-time sign-in link for a Pocket ID test account (admin or user)
login user="admin":
    docker compose exec pocket-id /app/pocket-id one-time-access-token {{user}} 2>/dev/null

# Export Caddy's local root certificate, for https://localhost and
# https://auth.localhost. Trust it once: browsers may refuse passkeys on a page
# with a certificate warning.
local-ca:
    docker compose cp caddy:/data/caddy/pki/authorities/local/root.crt local-ca.crt
    @echo "Wrote local-ca.crt. On macOS, trust it with:"
    @echo "  sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain local-ca.crt"

# Edit docs/diagrams/architecture.excalidraw in Excalidraw (or its VS Code extension).
# Render the README's architecture diagram as SVG (needs the Excalidraw CLI)
diagram:
    excalidraw render docs/diagrams/architecture.excalidraw --out docs/diagrams/architecture.svg --theme dark

# Stop the whole system
down:
    docker compose down

# End-to-end tests (Playwright, phone screen) against the whole stack with two
# copies of holler and Centrifugo. Needs `cd web && npx playwright install chromium`.
e2e *args: _require-env
    scripts/e2e.sh {{args}}

# Stop the end-to-end test containers
e2e-down:
    scripts/e2e.sh --down

_require-env:
    @test -f .env || { echo "No .env: run \`just keys\` first." >&2; exit 1; }

# Adds the local-only Pocket ID API key to an .env made before it existed.
_pocket-id-key:
    @scripts/seed-pocket-id.sh key
