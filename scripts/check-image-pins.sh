#!/bin/sh
# Fails if any image in the given compose files or Dockerfiles isn't pinned to
# an exact version. Allowed: a full x.y.z tag (optional "v" prefix and suffix
# such as "-alpine"), or an @sha256 digest. Refused: no tag, "latest", and
# partial versions such as "v6" or "8.12-alpine".
#
# Usage: scripts/check-image-pins.sh FILE...

set -eu

[ $# -gt 0 ] || { echo "usage: $0 FILE..." >&2; exit 2; }

awk '
function check(ref, line,    name, tag, i) {
	if (ref ~ /@sha256:[0-9a-f]+$/) {
		if (ref !~ /@sha256:[0-9a-f]{64}$/) bad(ref, line, "malformed digest")
		return
	}
	# The tag follows the last ":" after the last "/", so a registry port
	# (host:5000/name) is not mistaken for one.
	name = ref
	i = match(name, /\/[^\/]*$/)
	if (i) name = substr(name, i + 1)
	i = index(name, ":")
	if (!i) { bad(ref, line, "no tag"); return }
	tag = substr(name, i + 1)
	if (tag !~ /^v?[0-9]+\.[0-9]+\.[0-9]+([-+.][A-Za-z0-9.-]+)?$/)
		bad(ref, line, "tag \"" tag "\" is not an exact version")
}
function bad(ref, line, why) {
	printf "%s:%d: %s: %s\n", FILENAME, line, ref, why
	failed = 1
}
FNR == 1 { delete stages }
# Compose: image: <ref>, optionally quoted.
/^[[:space:]]*image:[[:space:]]*/ {
	ref = $0
	sub(/^[[:space:]]*image:[[:space:]]*/, "", ref)
	sub(/[[:space:]]+#.*$/, "", ref)
	gsub(/["\047]/, "", ref)
	check(ref, FNR)
	next
}
# Dockerfile: FROM [--platform=...] <ref> [AS <stage>]
toupper($1) == "FROM" {
	i = 2
	while ($i ~ /^--/) i++
	ref = $i
	if (toupper($(i + 1)) == "AS") stages[tolower($(i + 2))] = 1
	if (!(tolower(ref) in stages) && ref != "scratch") check(ref, FNR)
}
END { exit failed }
' "$@"
