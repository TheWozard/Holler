#!/bin/sh
# Tests for check-image-pins.sh: exact versions pass, everything else fails.

set -eu

here=$(cd "$(dirname "$0")" && pwd)
check="$here/check-image-pins.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
failures=0

expect() { # expect pass|fail <description> <file contents>
	printf '%s\n' "$3" >"$tmp/file"
	if "$check" "$tmp/file" >/dev/null 2>&1; then got=pass; else got=fail; fi
	if [ "$got" = "$1" ]; then
		echo "ok   $2"
	else
		echo "FAIL $2: got $got, want $1"
		failures=$((failures + 1))
	fi
}

expect pass "exact version"            "    image: redis:8.12.2-alpine"
expect pass "v-prefixed version"       "    image: centrifugo/centrifugo:v6.10.5"
expect pass "registry path"            "    image: ghcr.io/pocket-id/pocket-id:v3.0.0"
expect pass "registry port"            "    image: localhost:5000/holler:1.2.3"
expect pass "quoted"                   "    image: \"caddy:2.11.9-alpine\""
expect pass "digest"                   "FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5"
expect pass "build stage reference"    "FROM node:26.0.0-alpine AS web
FROM web"
expect pass "platform flag"            "FROM --platform=linux/amd64 golang:1.26.3-alpine AS build"
expect pass "scratch"                  "FROM scratch"

expect fail "latest"                   "    image: redis:latest"
expect fail "no tag"                   "    image: redis"
expect fail "major only"               "    image: centrifugo/centrifugo:v6"
expect fail "major.minor"              "    image: redis:8.12-alpine"
expect fail "named tag"                "    image: redis:alpine"
expect fail "registry port, no tag"    "    image: localhost:5000/holler"
expect fail "Dockerfile latest"        "FROM alpine:latest"
expect fail "Dockerfile no tag"        "FROM alpine"
expect fail "short digest"             "FROM alpine@sha256:abc"
expect fail "one bad among good"       "    image: redis:8.12.2-alpine
    image: caddy:2"
expect fail "stage names are per file" "FROM node:26.0.0-alpine AS web
FROM web
FROM node:latest"

# The real files must pass.
cd "$here/.."
if "$check" docker-compose.yml compose.dev.yml Dockerfile; then
	echo "ok   repository files"
else
	echo "FAIL repository files"
	failures=$((failures + 1))
fi

[ "$failures" -eq 0 ] || { echo "$failures failed"; exit 1; }
