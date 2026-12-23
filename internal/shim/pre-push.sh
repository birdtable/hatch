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
# The pin and its sum are the check, and a branch never picks its own: the same as origin/main's, they run as they are;
# different, they run only as an upgrade of the pinned hatch that the public checksum database vouches for.
# HATCH_ALLOW_HOOKS=1, the person's own grant, passes a pin that is no verified upgrade (a rollback, a changed sum, the
# proxy down); the refusals above stay.
refuse() {
	echo "pre-push: refused: $1" >&2
	exit 2
}
if [ "${HATCH_ALLOW_HOOKS:-}" != 1 ]; then
	main=$(git rev-parse -q --verify refs/remotes/origin/main 2>/dev/null) || main=none
	same=1
	# A CR at a line's end is the line end's; any other CR is a byte of the file.
	cr=$(printf '\r')
	unend() { LC_ALL=C sed "s/$cr\$//"; }
	for f in tools/hatch.mod tools/hatch.sum; do
		if [ ! -f "$f" ] || [ "$main" = none ] || ! git cat-file -e "$main:$f" 2>/dev/null; then
			refuse "$f is not origin/main's: there is no origin/main, or it holds no pin, or the file is missing; a branch never picks its own check"
		fi
		# Both sides lose the CR of each line end before they are hashed: a Windows checkout's line ends are no change of the pin.
		theirs=$(git cat-file blob "$main:$f" | unend | git hash-object --stdin)
		ours=$(unend <"$f" | git hash-object --stdin)
		[ "$theirs" = "$ours" ] || same=0
	done
	if [ "$same" = 0 ]; then
		# A birdtable/hatch version is the field after the module's name, in a require line or a block's.
		hatchv() { LC_ALL=C sed 's|//.*||' | LC_ALL=C awk '{ for (i = 1; i < NF; i++) if ($i == "github.com/birdtable/hatch") { print $(i + 1); exit } }'; }
		# The pin is read with each CR as a blank, as go reads it.
		# A differing pin holds only module, go, require and tool, and names hatch once: an exclude, a toolchain or a second
		# require could make go build another version than the one judged here.
		if ! LC_ALL=C sed 's|//.*||' tools/hatch.mod | LC_ALL=C tr '\r' ' ' | LC_ALL=C awk '
			/^[[:space:]]*\)/ { blk = ""; next }
			NF == 0 { next }
			{
				d = (blk != "") ? blk : $1
				if (d != "module" && d != "go" && d != "require" && d != "tool") bad = 1
				if (blk == "" && NF == 2 && $2 == "(") { blk = $1; next }
				for (i = 1; i <= NF; i++) if ($i == "github.com/birdtable/hatch") n++
			}
			END { if (bad) exit 3; if (n > 1) exit 4 }'; then
			refuse "tools/hatch.mod differs from origin/main's and holds a directive other than module, go, require and tool, or names github.com/birdtable/hatch more than once"
		fi
		new=$(tr '\r' ' ' <tools/hatch.mod | hatchv)
		old=$(git cat-file blob "$main:tools/hatch.mod" | tr '\r' ' ' | hatchv)
		case "$new" in v[0-9]*.[0-9]*.[0-9]*) ;; *) refuse "tools/hatch.mod differs from origin/main's and pins no release of github.com/birdtable/hatch" ;; esac
		case "$old" in v[0-9]*.[0-9]*.[0-9]*) ;; *) refuse "origin/main's tools/hatch.mod pins no release of github.com/birdtable/hatch to upgrade from" ;; esac
		if ! printf '%s.%s\n' "${new#v}" "${old#v}" | { IFS=. read -r a b c d e f; [ "$a" -gt "$d" ] || { [ "$a" -eq "$d" ] && { [ "$b" -gt "$e" ] || { [ "$b" -eq "$e" ] && [ "$c" -gt "$f" ]; }; }; }; }; then
			refuse "tools/hatch.mod pins github.com/birdtable/hatch $new, which is not newer than origin/main's $old: a pin only goes up"
		fi
		# The checksum database vouches for the version, with the user's own settings that would turn it off cleared.
		vouch() { env -u GONOSUMDB -u GONOSUMCHECK -u GOPRIVATE -u GOINSECURE -u GONOPROXY -u GOFLAGS GOENV=off GOTOOLCHAIN=local GOFLAGS= GOSUMDB=sum.golang.org GOPROXY=https://proxy.golang.org GOWORK=off "$@"; }
		tmp=$(mktemp -d) || refuse "no folder to check the pin in"
		got=$(cd "$tmp" && vouch go mod download -json "github.com/birdtable/hatch@$new" 2>/dev/null)
		rm -rf "$tmp"
		zip=$(printf '%s\n' "$got" | LC_ALL=C sed -n 's/^[[:space:]]*"Sum": "\(h1:[^"]*\)".*/\1/p')
		gomod=$(printf '%s\n' "$got" | LC_ALL=C sed -n 's/^[[:space:]]*"GoModSum": "\(h1:[^"]*\)".*/\1/p')
		if [ -z "$zip" ] || [ -z "$gomod" ]; then
			refuse "github.com/birdtable/hatch $new could not be downloaded and checked against the public checksum database"
		fi
		if ! unend <tools/hatch.sum | grep -Fxq "github.com/birdtable/hatch $new $zip" || ! unend <tools/hatch.sum | grep -Fxq "github.com/birdtable/hatch $new/go.mod $gomod"; then
			refuse "tools/hatch.sum does not hold the checksum the public database gives github.com/birdtable/hatch $new"
		fi
		# A version with a suffix, as a pseudo-version has, passes only where the new hatch's own go.mod requires that
		# module at that version, read from the go.mod the download above checked against the checksum database.
		odd=$(LC_ALL=C sed 's|//.*||' tools/hatch.mod | LC_ALL=C tr '\r' ' ' | LC_ALL=C awk '{ for (i = 1; i <= NF; i++) if ($i ~ /^v[0-9]+\.[0-9]+\.[0-9]+/ && $i !~ /^v[0-9]+\.[0-9]+\.[0-9]+$/) print $(i - 1) " " $i }')
		if [ -n "$odd" ]; then
			# The file's path is a JSON string: a Windows one has each backslash doubled, and & as \u0026.
			file=$(printf '%s\n' "$got" | LC_ALL=C sed -n 's/^[[:space:]]*"GoMod": "\(.*\)",\{0,1\}$/\1/p' | LC_ALL=C sed -e 's|\\\\|/|g' -e 's|\\u0026|\&|g')
			case "$file" in *\\*) file= ;; esac
			[ -f "$file" ] || refuse "the go.mod of github.com/birdtable/hatch $new cannot be read where go says it is"
			asked=$(LC_ALL=C sed 's|//.*||' "$file" | LC_ALL=C tr '\r' ' ' | LC_ALL=C awk '
				/^[[:space:]]*\)/ { blk = 0; next }
				$1 == "require" && $2 == "(" { blk = 1; next }
				blk && NF == 2 { print $1 " " $2 }
				!blk && $1 == "require" && NF == 3 { print $2 " " $3 }')
			# grep answers 1 when no line is left over; a match or a failure of grep's own refuses.
			printf '%s\n' "$odd" | LC_ALL=C grep -aFxvq -e "$asked"
			[ $? -eq 1 ] || refuse "tools/hatch.mod differs from origin/main's and names a version that is not a plain release vX.Y.Z (a pseudo-version, a prerelease or a suffix) and that github.com/birdtable/hatch $new does not require of that module"
		fi
		vouch env GOFLAGS=-modfile=tools/hatch.mod go mod verify >/dev/null 2>&1 || refuse "go mod verify fails for tools/hatch.mod"
		sel=$(vouch env GOFLAGS="-modfile=tools/hatch.mod -mod=readonly" go list -m -f '{{.Version}}' github.com/birdtable/hatch 2>/dev/null)
		[ "$sel" = "$new" ] || refuse "go would build github.com/birdtable/hatch ${sel:-nothing}, and tools/hatch.mod names $new"
	fi
fi
GOTOOLCHAIN=local GOWORK=off exec go tool -modfile=tools/hatch.mod hatch hook pre-push --remote="$1" --url="$2"
