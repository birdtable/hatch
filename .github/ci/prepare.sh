#!/usr/bin/env bash
# Fetches the modules the API gate's tools are built from (tools/apidiff.mod) before any test part starts: the gate's
# test runs with GOPROXY=off, so a download inside a test is an error that names the module.
set -euo pipefail
go mod download -modfile=tools/apidiff.mod
