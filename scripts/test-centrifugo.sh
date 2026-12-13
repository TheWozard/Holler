#!/usr/bin/env bash
# Runs the integration tests against two copies of holler, two Centrifugo
# nodes and Redis in Docker, under the project name holler-test so they never
# touch the stack from `just up`. Needs .env (`just keys`).
#
# - server/integration (Go): Centrifugo's config, through holler's client.
# - web *.compose.test.ts (Vitest): the transport contract against the real
#   Centrifugo adapters, with the host signed in to holler.
#
# Usage: scripts/test-centrifugo.sh [go test flags]
# Stop the containers afterwards with: scripts/test-centrifugo.sh --down

set -euo pipefail
cd "$(dirname "$0")/.."

compose=(docker compose -p holler-test -f docker-compose.yml -f compose.test.yml)

if [ "${1:-}" = --down ]; then
	exec "${compose[@]}" down
fi

[ -f .env ] || { echo "No .env: run \`just keys\` first." >&2; exit 1; }
set -a
# shellcheck disable=SC1091
. ./.env
set +a

"${compose[@]}" up -d --build --wait --wait-timeout 180 \
	--scale holler=2 --scale centrifugo=2 redis centrifugo holler

port() { "${compose[@]}" port "$@"; }
export CENTRIFUGO_WS_URLS="ws://$(port --index 1 centrifugo 8000)/connection/websocket,ws://$(port --index 2 centrifugo 8000)/connection/websocket"
export CENTRIFUGO_API_URLS="http://$(port --index 1 centrifugo 9000),http://$(port --index 2 centrifugo 9000)"
export REDIS_ADDR="$(port redis 6379)"
export HOLLER_URLS="http://$(port --index 1 holler 8080),http://$(port --index 2 holler 8080)"

(cd server && go test -race -count=1 -tags integration "$@" ./integration/...)

# A login for the test host, signed with .env's cookie keys. Kept in the
# environment only: never printed.
HOLLER_TEST_LOGIN_COOKIE="$(cd server && go run -tags integration ./integration/mintlogin)"
export HOLLER_TEST_LOGIN_COOKIE
(cd web && npm run test:compose)
