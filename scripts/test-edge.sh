#!/usr/bin/env bash
# Runs the edge proxy tests (server/edge) against the whole stack with two
# copies of holler and Centrifugo, under the project name holler-edge so they
# never touch the stack from `just up`. Needs .env (`just keys`).
#
# Usage: scripts/test-edge.sh [go test flags]
#   EDGE_LONG=1 also runs the 10-minute idle WebSocket test.
# Stop the containers afterwards with: scripts/test-edge.sh --down

set -euo pipefail
cd "$(dirname "$0")/.."

export EDGE_PROJECT=holler-edge
export EDGE_COMPOSE_FILES=docker-compose.yml:compose.edge.yml
compose=(docker compose -p "$EDGE_PROJECT" -f docker-compose.yml -f compose.edge.yml)

if [ "${1:-}" = --down ]; then
	exec "${compose[@]}" down -v
fi

[ -f .env ] || { echo "No .env: run \`just keys\` first." >&2; exit 1; }
set -a
# shellcheck disable=SC1091
. ./.env
set +a
# Its own port, so it can run next to `just up`.
export HOLLER_HTTPS_PORT=${EDGE_HTTPS_PORT:-18443}
# HTTPS with Caddy's local certificate, whatever .env chose.
export HOLLER_HTTP_PORT=${EDGE_HTTP_PORT:-18088}
export HOLLER_SITE_ADDRESS=localhost
export POCKET_ID_SITE_ADDRESS=auth.localhost

"${compose[@]}" up -d --build --wait --wait-timeout 240 \
	--scale holler=2 --scale centrifugo=2 caddy

export EDGE_URL="https://localhost:$HOLLER_HTTPS_PORT"
export EDGE_REPO="$PWD"
cd server
go test -race -count=1 -timeout 20m -tags edge "$@" ./edge/...
