#!/usr/bin/env bash
# Prints the failed Go tests of a `go test` log as one GitHub annotation.
# Usage: scripts/failed_tests.sh go-test.log
set -euo pipefail
[ -f "${1:-}" ] || exit 0 # an earlier step failed
out=$(grep -E -A12 -- '--- FAIL|^panic:|WARNING: DATA RACE|\[build failed\]|^FAIL' "$1" | head -60 || true)
[ -n "$out" ] || exit 0
out=${out//'%'/'%25'}
out=${out//$'\r'/'%0D'}
out=${out//$'\n'/'%0A'}
echo "::error title=Failed Go tests::$out"
