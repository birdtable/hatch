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
# The pin and its sum are the check, and a branch never picks its own: a pin or a sum that is not origin/main's is
# refused, unless the person has granted HATCH_ALLOW_HOOKS=1 on this push.
if [ "$HATCH_ALLOW_HOOKS" != 1 ]; then
	main=$(git rev-parse -q --verify refs/remotes/origin/main 2>/dev/null) || main=none
	for f in tools/hatch.mod tools/hatch.sum; do
		# Both sides lose their CRs before they are hashed: a Windows checkout's line ends are no change of the pin.
		theirs=$(git cat-file blob "$main:$f" 2>/dev/null | LC_ALL=C tr -d '\r' | git hash-object --stdin 2>/dev/null) || theirs=none
		ours=$(LC_ALL=C tr -d '\r' <"$f" 2>/dev/null | git hash-object --stdin 2>/dev/null) || ours=none
		if [ ! -f "$f" ] || [ "$main" = none ] || ! git cat-file -e "$main:$f" 2>/dev/null || [ "$theirs" != "$ours" ]; then
			echo "pre-push: refused: $f is not origin/main's: a branch never picks its own check; land the pin on main, or the person sets HATCH_ALLOW_HOOKS=1" >&2
			exit 2
		fi
	done
fi
GOWORK=off exec go tool -modfile=tools/hatch.mod hatch hook pre-push --remote="$1" --url="$2"
