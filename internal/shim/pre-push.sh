#!/bin/sh
# hatch's pre-push shim: the check is the hatch that tools/hatch.mod pins. Change the pin, never this file.
if [ -e vendor ] || LC_ALL=C grep -aEq '^[[:space:]]*replace([[:space:](]|$)' tools/hatch.mod; then
	echo 'pre-push: refused: vendor/ or a replace in tools/hatch.mod would stand in for the pinned hatch' >&2
	exit 2
fi
# Each birdtable module there is code in the check: unquoted, and at a release, judged before go builds any of it.
# The pin is read as bytes: in another locale, or taken for a binary file, a line could go unjudged.
if LC_ALL=C grep -aq '["`]' tools/hatch.mod || LC_ALL=C sed 's|//.*||' tools/hatch.mod |
	LC_ALL=C grep -aiE 'birdtable/[^[:space:]]*[[:space:]]+[^[:space:]]' |
	LC_ALL=C grep -aEvq '[Bb][Ii][Rr][Dd][Tt][Aa][Bb][Ll][Ee]/[^[:space:]]*[[:space:]]+v[0-9]+\.[0-9]+\.[0-9]+([[:space:]]|$)'; then
	echo 'pre-push: refused: tools/hatch.mod must name each github.com/birdtable module unquoted, at a release vX.Y.Z' >&2
	exit 2
fi
GOWORK=off exec go tool -modfile=tools/hatch.mod hatch hook pre-push --remote="$1" --url="$2"
