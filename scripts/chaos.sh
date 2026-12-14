#!/usr/bin/env bash
# Chaos test in kind or minikube: run an EvalRun against the fake model while killing
# worker pods and operator pods, then check that every sample was counted
# exactly once.
#
# Property checked: whatever gets killed, the finished run reports exactly
# 3N samples with 2N verified (see config/e2e/fake-model.yaml), never more
# (double counting) and never fewer (lost results).
#
# Needs: kind or minikube, kubectl, docker. Run from the repository root:
#   scripts/chaos.sh                          # kind cluster "eval-chaos"
#   CLUSTER=evals scripts/chaos.sh
#   CLUSTER_TOOL=minikube scripts/chaos.sh    # minikube profile "minikube"
# The cluster is created if it doesn't exist, and kept afterwards.
set -euo pipefail

CLUSTER_TOOL=${CLUSTER_TOOL:-kind}
case $CLUSTER_TOOL in
  kind)     CLUSTER=${CLUSTER:-eval-chaos} ;;
  minikube) CLUSTER=${CLUSTER:-minikube} ;;
  *) echo "CLUSTER_TOOL must be kind or minikube, not '$CLUSTER_TOOL'" >&2; exit 2 ;;
esac
RUN=e2e-fake-model
SAMPLES=2
EXPECT_TOTAL=$((3 * SAMPLES))
EXPECT_VERIFIED=$((2 * SAMPLES))
TIMEOUT_SECONDS=${TIMEOUT_SECONDS:-1800}
KILL_EVERY=${KILL_EVERY:-20}

log() { echo "[$(date +%H:%M:%S)] $*"; }

if [[ $CLUSTER_TOOL == kind ]]; then
  if ! kind get clusters | grep -qx "$CLUSTER"; then
    log "creating kind cluster $CLUSTER"
    kind create cluster --name "$CLUSTER"
  fi
  kubectl config use-context "kind-$CLUSTER" >/dev/null
else
  if ! minikube status -p "$CLUSTER" >/dev/null 2>&1; then
    log "starting minikube profile $CLUSTER"
    minikube start -p "$CLUSTER" --memory 8g --cpus 4
  fi
  kubectl config use-context "$CLUSTER" >/dev/null
fi

log "building and loading images"
# The operator image is built for the kind/minikube node's own architecture;
# the worker image is linux/amd64 only (Dafny), emulated on arm64 nodes.
make docker-build IMG=eval-operator:dev PLATFORM="linux/$(docker version -f '{{.Server.Arch}}')"
make docker-build-worker WORKER_IMG=eval-worker:dev
if [[ $CLUSTER_TOOL == kind ]]; then
  kind load docker-image eval-operator:dev eval-worker:dev --name "$CLUSTER"
else
  minikube image load -p "$CLUSTER" --overwrite=true eval-operator:dev eval-worker:dev
fi

log "deploying"
kubectl apply -f config/crd/bases
kubectl apply -f config/rbac -f config/manager
# The tag stays :dev, so a redeploy doesn't change the Deployment: restart it
# so that pods from an earlier run pick up the freshly loaded image.
kubectl -n eval-operator-system rollout restart deploy/eval-operator
kubectl -n eval-operator-system rollout status deploy/eval-operator --timeout=180s
kubectl delete evalrun "$RUN" --ignore-not-found --wait
kubectl apply -f config/samples/problems.yaml -f config/samples/evalsuite.yaml \
  -f config/samples/results-pvc.yaml -f config/e2e/fake-model.yaml
kubectl rollout status deploy/fake-model --timeout=180s

phase() { kubectl get evalrun "$RUN" -o jsonpath='{.status.phase}' 2>/dev/null || true; }

log "disrupting every ${KILL_EVERY}s until the run finishes"
start=$SECONDS
round=0
while :; do
  p=$(phase)
  if [[ "$p" == Succeeded || "$p" == Failed ]]; then break; fi
  if (( SECONDS - start > TIMEOUT_SECONDS )); then
    log "timed out waiting for the run (phase '$p')"; exit 1
  fi
  sleep "$KILL_EVERY"
  round=$((round + 1))
  case $((round % 3)) in
    0) # kill the leader (and its standby) mid-run
       log "killing operator pods"
       kubectl -n eval-operator-system delete pod -l app=eval-operator --wait=false ;;
    1) # kill one running worker pod
       pod=$(kubectl get pods -l evals.kungergely92.dev/run="$RUN" \
             --field-selector=status.phase=Running -o name | head -1)
       if [[ -n "$pod" ]]; then log "killing $pod"; kubectl delete "$pod" --wait=false; fi ;;
    2) log "no disruption this round" ;;
  esac
done

total=$(kubectl get evalrun "$RUN" -o jsonpath='{.status.results.totalSamples}')
verified=$(kubectl get evalrun "$RUN" -o jsonpath='{.status.results.verifiedSamples}')
complete=$(kubectl get evalrun "$RUN" -o jsonpath='{.status.conditions[?(@.type=="ResultsComplete")].status}')
log "phase=$(phase) total=${total:-0} verified=${verified:-0} resultsComplete=$complete"
kubectl get evalrun "$RUN"

if [[ "$(phase)" != Succeeded ]]; then
  log "FAIL: run did not succeed"; exit 1
fi
if [[ "${total:-0}" != "$EXPECT_TOTAL" || "${verified:-0}" != "$EXPECT_VERIFIED" ]]; then
  log "FAIL: expected total=$EXPECT_TOTAL verified=$EXPECT_VERIFIED"; exit 1
fi
log "PASS: every sample counted exactly once"
