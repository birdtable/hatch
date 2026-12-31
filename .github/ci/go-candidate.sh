#!/usr/bin/env bash
# prepare of the candidate leg of go-ahead in daily.yml: a prepare script takes no argument.
exec bash "$(dirname "$0")/go-ahead.sh" candidate
