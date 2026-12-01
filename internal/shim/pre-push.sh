#!/bin/sh
# hatch's pre-push shim: the check is the hatch that tools/hatch.mod pins. Change the pin, never this file.
if [ -e vendor ] || grep -Eq '^[[:space:]]*replace([[:space:](]|$)' tools/hatch.mod; then
	echo 'pre-push: refused: vendor/ or a replace in tools/hatch.mod would stand in for the pinned hatch' >&2
	exit 2
fi
# Each birdtable module there is code in the check: unquoted, and at a release, judged before go builds any of it.
if grep -q '["`]' tools/hatch.mod || sed 's|//.*||' tools/hatch.mod |
	grep -E 'birdtable/[^[:space:]]*[[:space:]]+[^[:space:]]' |
	grep -Evq 'birdtable/[^[:space:]]*[[:space:]]+v[0-9]+\.[0-9]+\.[0-9]+([[:space:]]|$)'; then
	echo 'pre-push: refused: tools/hatch.mod must name each github.com/birdtable module unquoted, at a release vX.Y.Z' >&2
	exit 2
fi
GOWORK=off exec go tool -modfile=tools/hatch.mod hatch hook pre-push "$@"
