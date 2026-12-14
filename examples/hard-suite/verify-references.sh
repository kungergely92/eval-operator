#!/usr/bin/env bash
# Checks every reference solution with the local Dafny CLI, using the same
# flags as the worker. Every file must verify before the suite is used:
# a problem without a valid solution only produces failed sessions.
set -uo pipefail
cd "$(dirname "$0")/reference"
fail=0
for f in *.dfy; do
  if out=$(dafny verify --cores 1 --verification-time-limit 120 "$f" 2>&1); then
    echo "ok    $f"
  else
    echo "FAIL  $f"; echo "$out" | sed 's/^/      /'; fail=1
  fi
done
exit $fail
