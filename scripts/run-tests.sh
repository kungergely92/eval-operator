#!/usr/bin/env bash
# Regenerates the Dafny golden files in internal/verify/dafny/testdata: runs
# the local `dafny` CLI on every .dfy file and records its output (.out) and
# exit code (.exit), plus the Dafny version they came from. The Go tests
# compare the verifier's classification against these files, so rerun this
# after changing Dafny versions (keep DAFNY_VERSION in Dockerfile.worker in
# sync with dafny-version.txt).
set -uo pipefail
cd "$(dirname "$0")/../internal/verify/dafny/testdata"
dafny --version > dafny-version.txt 2>&1
for f in *.dfy; do
  lim=20000000; [ "$f" = out_of_resource.dfy ] && lim=1
  dafny verify --cores 1 --resource-limit "$lim" --verification-time-limit 0 "$f" > "${f%.dfy}.out" 2>&1
  echo $? > "${f%.dfy}.exit"
done
ls
