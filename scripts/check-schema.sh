#!/usr/bin/env bash
# Checks hand-written objects against the CRD schema on a real API server
# (envtest; no cluster needed). Prints each object as stored, with defaults,
# or the validation errors.
#
# Run from the repository root:
#   scripts/check-schema.sh                     # uses hack/schemacheck/objects.yaml
#   scripts/check-schema.sh my-objects.yaml
set -euo pipefail
cd "$(dirname "$0")/.."

FILE=${1:-hack/schemacheck/objects.yaml}

# Regenerate the CRDs so marker changes are picked up, and make sure the
# envtest binaries (kube-apiserver, etcd) are installed.
make -s manifests setup-envtest
ASSETS=$(bin/setup-envtest use 1.35.x --bin-dir "$PWD/bin" -p path)

KUBEBUILDER_ASSETS="$ASSETS" go run ./hack/schemacheck config/crd/bases "$FILE"
