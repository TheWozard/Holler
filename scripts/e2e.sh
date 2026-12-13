#!/usr/bin/env bash
# Runs the end-to-end tests (web/e2e, Playwright) against the whole stack with
# two copies of holler and Centrifugo behind Caddy, under the project name
# holler-e2e so they never touch the stack from `just up`. Needs .env
# (`just keys`) and Playwright's Chromium (`cd web && npx playwright install
# chromium`).
#
# The stack has no sign-in provider, so the host signs in with a login cookie
# from server/integration/mintlogin. The OIDC flow itself is tested by
# `go test` against a fake provider.
#
# Usage: scripts/e2e.sh [playwright test flags]
# Stop the containers afterwards with: scripts/e2e.sh --down

set -euo pipefail
cd "$(dirname "$0")/.."

compose=(docker compose -p holler-e2e -f docker-compose.yml)

if [ "${1:-}" = --down ]; then
	exec "${compose[@]}" down -v
fi

[ -f .env ] || { echo "No .env: run \`just keys\` first." >&2; exit 1; }
set -a
# shellcheck disable=SC1091
. ./.env
set +a
# Its own port, so it can run next to `just up`. Browsers send this origin,
# and holler and Centrifugo only accept their own.
# HTTPS with Caddy's local certificate, whatever .env chose.
export HOLLER_HTTPS_PORT=${E2E_HTTPS_PORT:-28443}
export HOLLER_HTTP_PORT=${E2E_HTTP_PORT:-28088}
export HOLLER_SITE_ADDRESS=localhost
export POCKET_ID_SITE_ADDRESS=auth.localhost
export HOLLER_PUBLIC_URL="https://localhost:$HOLLER_HTTPS_PORT"

"${compose[@]}" up -d --build --wait --wait-timeout 240 \
	--scale holler=2 --scale centrifugo=2 caddy

export E2E_URL="$HOLLER_PUBLIC_URL"
# A login for the test host. Kept in the environment only: never printed.
E2E_LOGIN_COOKIE="$(cd server && go run -tags integration ./integration/mintlogin)"
export E2E_LOGIN_COOKIE
cd web
npx playwright test "$@"
