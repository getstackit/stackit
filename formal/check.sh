#!/usr/bin/env bash
set -euo pipefail

# go run masks the runner's exit 75, which tells Trib to retry unavailable tools.
dir="$(mktemp -d)"
cleanup() { rm -f "$dir/check"; rmdir "$dir"; }
trap cleanup EXIT
go build -o "$dir/check" ./formal
"$dir/check" "$@"
