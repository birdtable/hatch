#!/usr/bin/env bash
# The Go of one leg of daily.yml's go-ahead, newest or candidate: written to GITHUB_ENV as GOTOOLCHAIN, which the
# test step of the hunt then runs under. go.mod is not written. go.dev lists every release, the newest first, so what
# stands above the newest stable one is the candidate. Its text is data: it is used only in the form of a Go version.
set -euo pipefail

red() {
  echo "::error title=go-ahead::$*"
  exit 1
}

list=$(curl -fsSL --retry 3 --max-time 60 'https://go.dev/dl/?mode=json&include=all') || red "go.dev's list of releases cannot be read"
newest=$(jq -r 'map(select(.stable))[0].version' <<<"$list") || red "go.dev's list of releases cannot be read"
first=$(jq -r '.[0].version' <<<"$list") || red "go.dev's list of releases cannot be read"

release='^go[0-9]+\.[0-9]+(\.[0-9]+)?$'
candidate='^go[0-9]+\.[0-9]+(\.[0-9]+)?rc[0-9]+$'
beta='^go[0-9]+\.[0-9]+(\.[0-9]+)?beta[0-9]+$'
[[ $newest =~ $release ]] || red "go.dev's newest stable release does not read as a Go version"
ahead=
if [[ $first =~ $candidate ]]; then
  ahead=$first
elif ! [[ $first =~ $release || $first =~ $beta ]]; then
  red "go.dev's first entry does not read as a Go version"
fi

case ${1:-} in
newest) version=$newest ;;
candidate) version=$ahead ;;
*) red "the leg is newest or candidate" ;;
esac
if [ -z "$version" ]; then
  echo "go-ahead: no release candidate newer than $newest; the test runs under the repository's own Go" | tee -a "$GITHUB_STEP_SUMMARY"
  exit 0
fi

# Asked of that Go itself, which also fetches it, checked against Go's checksum database, before the test's clock.
answer=$(GOTOOLCHAIN=$version go env GOVERSION) || red "$version cannot be had"
[ "$answer" = "$version" ] || red "asked for $version, and go answers $answer"
echo "GOTOOLCHAIN=$version" >>"$GITHUB_ENV"
echo "go-ahead: the $1 is $version" | tee -a "$GITHUB_STEP_SUMMARY"
