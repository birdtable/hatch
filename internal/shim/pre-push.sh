#!/bin/sh
# hatch's pre-push shim: the check is the hatch that tools/hatch.mod pins. Change the pin, never this file.
GOWORK=off exec go tool -modfile=tools/hatch.mod hatch hook pre-push "$@"
