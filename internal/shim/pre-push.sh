#!/bin/sh
# hatch's pre-push shim: the check is the hatch that tools/hatch.mod pins. Change the pin, never this file.
if [ -e vendor ] || grep -Eq '^[[:space:]]*replace([[:space:](]|$)' tools/hatch.mod; then
	echo 'pre-push: refused: vendor/ or a replace in tools/hatch.mod would stand in for the pinned hatch' >&2
	exit 2
fi
GOWORK=off exec go tool -modfile=tools/hatch.mod hatch hook pre-push "$@"
