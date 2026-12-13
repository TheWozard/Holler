#!/usr/bin/env bash
# Local testing only: creates test accounts in Pocket ID, and Holler's OIDC
# client if .env doesn't name one of your own. Safe to run again: anything that
# already exists is left alone.
#
#   scripts/seed-pocket-id.sh key           add POCKET_ID_STATIC_API_KEY to .env if missing
#   scripts/seed-pocket-id.sh seed <url>    seed Pocket ID, reached at <url>
#
# The accounts have no passkeys: sign in with a one-time link from
# `just login <user>`, then add a passkey if you like.
#
# Seeding uses Pocket ID's API with POCKET_ID_STATIC_API_KEY, which is never
# set in production, and refuses to run unless Pocket ID is on localhost or a
# *.localhost name. When it writes Holler's client to .env, it restarts holler
# in Docker (COMPOSE, if running) so it picks up the new settings.

set -euo pipefail

env_file=${ENV_FILE:-.env}
users=(
	# username  admin  name
	"admin true Admin"
	"user false User"
)
client_id=holler

die() { echo "seed-pocket-id: $*" >&2; exit 1; }

# The value of KEY in .env, or nothing. Values are never printed.
env_get() {
	sed -n "s/^$1=//p" "$env_file" | tail -n 1
}

# Sets KEY to the value in $value: replaces "KEY=…" or "# KEY=…", else appends.
# The value goes through the environment, not the command line.
env_set() {
	local tmp
	tmp=$(mktemp "$env_file.XXXXXX")
	KEY=$1 awk '
		BEGIN { k = ENVIRON["KEY"]; v = ENVIRON["value"]; done = 0 }
		!done && ($0 ~ "^" k "=" || $0 ~ "^# " k "=") { print k "=" v; done = 1; next }
		{ print }
		END { if (!done) print k "=" v }
	' "$env_file" >"$tmp"
	chmod 600 "$tmp"
	mv "$tmp" "$env_file"
}

ensure_key() {
	[ -f "$env_file" ] || die "no $env_file: run \`just keys\` first"
	[ -n "$(env_get POCKET_ID_STATIC_API_KEY)" ] && return
	value=$(openssl rand 32 | openssl base64 -A | tr '+/' '-_' | tr -d '=') \
		env_set POCKET_ID_STATIC_API_KEY
	echo "Added POCKET_ID_STATIC_API_KEY to $env_file (local testing only)."
}

api() {
	local method=$1 path=$2
	shift 2
	curl -sS --fail-with-body ${curl_tls[@]+"${curl_tls[@]}"} -X "$method" \
		-H "X-API-KEY: $api_key" -H 'Content-Type: application/json' \
		"$base/api$path" "$@"
}

seed() {
	base=${1%/}
	[ -n "$base" ] || die "usage: $0 seed <pocket id url>"
	command -v jq >/dev/null || die "jq is required"

	local host
	host=$(printf '%s' "$base" | sed -E 's#^https?://([^/:]+).*#\1#')
	case "$host" in
	localhost | *.localhost | 127.0.0.1) ;;
	*) echo "Not seeding Pocket ID at $host: test accounts are for local stacks only."; return ;;
	esac

	api_key=$(env_get POCKET_ID_STATIC_API_KEY)
	[ -n "$api_key" ] || die "POCKET_ID_STATIC_API_KEY isn't set in $env_file"

	# The full stack serves Pocket ID through Caddy, with a certificate from
	# Caddy's local CA.
	curl_tls=()
	if [[ $base == https://* ]]; then
		ca=$(mktemp)
		trap 'rm -f "$ca"' EXIT
		${COMPOSE:-docker compose} cp caddy:/data/caddy/pki/authorities/local/root.crt "$ca" >/dev/null 2>&1 ||
			die "can't read Caddy's local CA certificate"
		curl_tls=(--cacert "$ca")
	fi

	api GET /admin/users >/dev/null || die "Pocket ID's API refused the key; restart Pocket ID after adding it"

	local line name admin first existing
	for line in "${users[@]}"; do
		read -r name admin label <<<"$line"
		existing=$(api GET "/admin/users?search=$name" | jq -r --arg u "$name" '.data[] | select(.username == $u) | .id')
		[ -n "$existing" ] && continue
		api POST /admin/users -d "$(jq -n --arg u "$name" --arg l "$label" --argjson a "$admin" '{
			username: $u, email: ($u + "@example.com"), emailVerified: true,
			firstName: "Test", lastName: $l, displayName: ("Test " + $l), isAdmin: $a
		}')" >/dev/null
		echo "Created Pocket ID user $name$([ "$admin" = true ] && echo ' (admin)')."
	done

	seed_client
}

# Holler's client, unless .env already names a client of your own.
seed_client() {
	local current status secret
	current=$(env_get OIDC_CLIENT_ID)
	if [ -n "$current" ] && [ "$current" != "$client_id" ]; then
		return
	fi

	status=$(curl -sS ${curl_tls[@]+"${curl_tls[@]}"} -o /dev/null -w '%{http_code}' \
		-H "X-API-KEY: $api_key" "$base/api/admin/clients/$client_id")
	if [ "$status" = 404 ]; then
		local public_url
		public_url=$(env_get HOLLER_PUBLIC_URL)
		secret=$(api POST /admin/clients -d "$(jq -n --arg id "$client_id" --arg cb "${public_url%/}/auth/callback" '{
			id: $id, name: "Holler (local)", isPublic: false, pkceEnabled: false,
			callbackURLs: ([$cb, "http://localhost:8080/auth/callback"] | unique),
			logoutCallbackURLs: [], isGroupRestricted: false, skipConsent: true,
			credentials: {federatedIdentities: []},
			accessTokenDurationMinutes: 60, refreshTokenDurationMinutes: 43200
		}')" | jq -r '.createdSecret.secret')
		echo "Created Pocket ID client $client_id."
	elif [ "$status" = 200 ] && [ -z "$(env_get OIDC_CLIENT_SECRET)" ]; then
		secret=$(api POST "/admin/clients/$client_id/secrets" -d '{"expiresAt":null}' | jq -r '.secret')
		echo "Made a new secret for Pocket ID client $client_id."
	elif [ "$status" = 200 ]; then
		return
	else
		die "checking client $client_id: HTTP $status"
	fi
	[ -n "$secret" ] && [ "$secret" != null ] || die "Pocket ID returned no client secret"

	local issuer
	issuer=$(env_get OIDC_ISSUER_URL)
	value=${issuer:-$(env_get POCKET_ID_URL)} env_set OIDC_ISSUER_URL
	value=$client_id env_set OIDC_CLIENT_ID
	value=$secret env_set OIDC_CLIENT_SECRET
	echo "Wrote Holler's client to $env_file."
	restart_holler
}

# Recreates holler's containers with the new settings, keeping their number.
# The values are passed explicitly: `just` loaded the old .env into the
# environment, which would override the file.
restart_holler() {
	local compose=${COMPOSE:-docker compose} copies
	# With another env file (ENV_FILE, for tests), only restart a stack named in
	# COMPOSE: the default project belongs to the real .env.
	if [ -n "${ENV_FILE:-}" ] && [ -z "${COMPOSE:-}" ]; then
		return 0
	fi
	copies=$($compose ps -q holler 2>/dev/null | wc -l | tr -d ' ')
	[ "$copies" -gt 0 ] || return 0
	OIDC_ISSUER_URL=$(env_get OIDC_ISSUER_URL) OIDC_CLIENT_ID=$(env_get OIDC_CLIENT_ID) \
		OIDC_CLIENT_SECRET=$(env_get OIDC_CLIENT_SECRET) \
		$compose up -d --wait --no-deps --scale "holler=$copies" holler
}

case "${1:-}" in
key) ensure_key ;;
seed) seed "${2:-}" ;;
*) die "usage: $0 key | seed <pocket id url>" ;;
esac
