# eval-operator

[![eval-operator CI](https://github.com/kungergely92/eval-operator/actions/workflows/eval-operator.yml/badge.svg)](https://github.com/kungergely92/eval-operator/actions/workflows/eval-operator.yml)

A Kubernetes operator that evaluates models on formal-verification problems.
An `EvalRun` sends each problem in an `EvalSuite` to a model (any
OpenAI-compatible endpoint, such as vLLM), checks every answer with a verifier
(currently Dafny), and reports how many samples verified.

## Installation

You need a Kubernetes cluster (1.25+), Helm 3, and an OpenAI-compatible model
endpoint the cluster can reach. This example runs the hard problem suites in
[`examples/hard-suite`](examples/hard-suite) against Claude Haiku 5.5, with the
images CI publishes to ghcr.io. Commands run from the repository root.

> [!IMPORTANT]
> **The worker image is linux/amd64 only.** Dafny publishes Linux release
> builds for x64 only, so `ghcr.io/kungergely92/eval-worker` has no arm64
> variant (the operator image has both). On arm64 nodes worker pods fail with
> `ImagePullBackOff` (`no matching manifest for linux/arm64`).
>
> To test locally on ARM platform
>
> ```bash
> minikube start --driver=docker --container-runtime=docker --cpus=4 --memory=8g
> docker pull --platform linux/amd64 ghcr.io/kungergely92/eval-worker:0.1.1
> minikube image load ghcr.io/kungergely92/eval-worker:0.1.1
> ```
>
> Load the tag your values use (`worker.image.tag`, by default the chart's
> `appVersion`). `minikube image load` warns that the image doesn't match the
> node's architecture; that is expected.

**1. CRDs.** On a cluster without them, `helm install` installs them from
`charts/eval-operator/crds/`. To install them explicitly:

```bash
kubectl apply -f charts/eval-operator/crds/
kubectl get crd | grep evals.kungergely92.dev
```

**2. Namespace and API key.** Keep the key in its own Secret rather than in
Helm's values.

The example run uses the model Haiku from Anthropic, export your API key first to create a secret.

```bash
kubectl create namespace test-ant-api
kubectl -n test-ant-api create secret generic anthropic-api \
  --from-literal=api-key="$ANTHROPIC_API_KEY"
```

**3. Operator, suites and a run:**

```bash
helm install haiku charts/eval-operator -n test-ant-api \
  -f examples/hard-suite/values.yaml \
  --set evalRun.model.apiKey.existingSecret=anthropic-api
```

**4. Watch it:**

```bash
kubectl -n test-ant-api get evalruns -w
kubectl -n test-ant-api describe evalrun "<evalrun-name>"
```

**5. Read the results.** Workers write full results to the `eval-results` PVC,
one folder per run: `<run>/shard-NNN-attempt-N.json` (every sample, with its
attempts and transcript) and `<run>/shard-NNN-attempt-N.sessions.jsonl` (one
conversation per line). To get at them, start a pod that mounts the PVC:

```bash
kubectl -n test-ant-api apply -f - <<'EOF'
apiVersion: v1
kind: Pod
metadata:
  name: results-reader
spec:
  containers:
    - name: reader
      image: busybox:1.37
      command: ["sleep", "infinity"]
      volumeMounts:
        - name: results
          mountPath: /results
          readOnly: true
  volumes:
    - name: results
      persistentVolumeClaim:
        claimName: eval-results
EOF
kubectl -n test-ant-api wait --for=condition=Ready pod/results-reader
```

Then list, read or copy the files:

```bash
kubectl -n test-ant-api exec results-reader -- ls -R /results
kubectl -n test-ant-api exec results-reader -- \
  cat /results/<evalrun-name>/shard-000-attempt-0.sessions.jsonl | jq .
# Copy one run's folder to your machine:
kubectl -n test-ant-api cp results-reader:/results/<evalrun-name> ./results/<evalrun-name>
# When done:
kubectl -n test-ant-api delete pod results-reader
```

Only a shard attempt that succeeds writes files, so a failed run may have
files for some of its shards only. With a ReadWriteOnce volume on a multi-node
cluster, the reader pod has to run on the same node as the workers, or after
the run has finished. `helm uninstall` keeps the PVC, so results survive it.

For your own endpoint, such as vLLM, override `evalRun.model.endpoint` and
`evalRun.model.name`, and set `evalRun.model.temperature=""` so the worker's
default temperatures apply (Haiku 5.5 rejects the parameter, hence `none` in
the example). Without an API key, leave out the Secret and `existingSecret`.

## EvalSuite and EvalRun

A sample can be a single answer or a **session**: with `maxTurns` above 1,
every answer that doesn't verify goes back to the model with the verifier's
feedback, and the model repairs it, until it verifies or the turns run out.
Every session is recorded in full (`*.sessions.jsonl`, one chat-format
conversation per line), so the verified ones can be used as fine-tuning data
for proof repair.

A suite has one of two task types:

- `Implement`: the model writes code (plus any proof annotations it needs) against a fixed specification
- `CompleteProof`: the code is given; the model adds the missing proof annotations, such as loop invariants

```
EvalSuite ──(problems ConfigMap)──┐
                                  ▼
EvalRun ──► operator ──► shard Job 0 ──► model endpoint ──► verifier ──► results
                    ├──► shard Job 1 ──► ...
                    └──► ... (at most maxParallelShards at a time)
```

## What's implemented

- `EvalRun` and `EvalSuite` APIs with validation, defaults, an immutable run spec and printer columns
- the reconciler shards a suite, runs one Job per shard attempt (capped by `maxParallelShards`),
  retries failed shards, collects results and sets phase and conditions
- the worker (`cmd/worker`): prompts the model, assembles and checks the answer, runs Dafny,
  reports a summary to the operator and writes full results to an optional volume
- cheating checks (`internal/verify`): forbidden constructs, a body-only `Implement` answer that
  can't touch the specification, and a token-level "code unchanged" check for `CompleteProof`
- hardened worker pods, Prometheus metrics, envtest controller tests, a kind chaos test

CI (`.github/workflows/eval-operator.yml`) runs the tests and builds both images on every
push, and publishes them to GitHub Container Registry on version tags. `scripts/chaos.sh`
has not been run yet; see the next steps.

The operator doesn't serve models: point an `EvalRun` at any OpenAI-compatible endpoint you
already run, such as vLLM.

## More ways to run it

**Smoke test, no GPU.** The worker image includes a deterministic fake model;
the chart can deploy it and point a run at it:

```bash
helm install evals charts/eval-operator -n evals --create-namespace \
  --set fakeModel.enabled=true --set evalRun.enabled=true
kubectl -n evals get evalruns -w
```

With the chart's defaults (`samplesPerProblem: 5`, `maxTurns: 3`) the run ends
`Succeeded` with 15 of 15 samples verified: the fake model's first answer to
Max cheats and is rejected, and its repair on the second turn verifies. With
`--set evalRun.maxTurns=1` it's 10 of 15.

**Against your model:**

```bash
helm install evals charts/eval-operator -n evals --create-namespace \
  --set evalRun.enabled=true \
  --set evalRun.model.endpoint=http://vllm.vllm.svc.cluster.local:8000/v1 \
  --set evalRun.model.name=Qwen/Qwen2.5-Coder-7B-Instruct
```

Everything you'd typically change is in
[`charts/eval-operator/values.yaml`](charts/eval-operator/values.yaml), with
comments: both images (repository, tag, pull secrets), the problem suites
(add your own Dafny problems there), the run settings (`samplesPerProblem`,
`maxTurns`, shard size and parallelism, retries, worker resources), the model's
API key (an existing Secret or a value), the results PVC (size, storage
class), and the operator's replicas, resources and scheduling.

An EvalRun's spec is immutable, because a run is an experiment record. For
another run, give it a new name:

```bash
helm upgrade evals charts/eval-operator -n evals --reuse-values \
  --set evalRun.name=dafny-basics-002 --set evalRun.maxTurns=1
```

The chart installs the CRDs from `charts/eval-operator/crds/`. Helm never
upgrades or deletes CRDs, so after an upgrade that changes them, apply that
folder with `kubectl apply -f`. `helm uninstall` keeps the results PVC.

### Images

The chart defaults to `ghcr.io/kungergely92/eval-operator` and
`ghcr.io/kungergely92/eval-worker`, tagged with the chart's `appVersion`. CI
publishes them for every version tag. To build and push your own (both are
`linux/amd64`, also when built on an Apple Silicon Mac):

```bash
make docker-build docker-build-worker docker-push \
  IMG=registry.example.com/evals/eval-operator:v0.1.0 \
  WORKER_IMG=registry.example.com/evals/eval-worker:v0.1.0
```

and install with `--set image.repository=registry.example.com/evals/eval-operator`,
`--set worker.image.repository=registry.example.com/evals/eval-worker` and
`--set image.tag=v0.1.0 --set worker.image.tag=v0.1.0`. For a private
registry, see `imagePullSecrets` in `values.yaml`.

### Without Helm

The plain manifests in `config/` do the same with `make`:

```bash
make deploy IMG=<operator image>              # CRDs, RBAC, operator
# set spec.model in config/samples/evalrun.yaml, then:
make samples WORKER_IMG=<worker image>        # problems, suites, results PVC, run
```

Full per-sample results and sessions go to the `eval-results` PVC. On a
multi-node cluster use a ReadWriteMany storage class for it.

## Development

From the repository root:

```bash
go mod tidy          # pulls in envtest's dependencies (run once)
make generate        # writes api/v1alpha1/zz_generated.deepcopy.go
make manifests       # writes config/crd/bases/*.yaml and config/rbac/role.yaml
make test-plan       # shard planning tests only (fast, no envtest)
make test            # everything, including envtest controller tests
```

The code does not compile before `make generate` has run, because the API types
need their generated DeepCopy methods.

Run the controller on your machine against a local kind cluster:

```bash
make install         # CRDs
make run             # controller runs on your machine, talks to the cluster
make samples         # in another terminal
kubectl get evalruns
```

`make help` lists every target.

## Design decisions

| Decision | Why |
|---|---|
| One Job per shard, owned by the EvalRun via a controller owner reference | Deleting a run garbage-collects its Jobs; Job changes re-trigger the run's reconcile (`Owns`) |
| Deterministic shard plan (`plan.Shards`) and Job names | Reconcile can crash at any point and restart from scratch; same input gives the same shards and names, so retries are idempotent (`AlreadyExists` = already done) |
| Spec is immutable (CEL rule) | A run is an experiment record; editing it halfway would mix two experiments' results |
| Status holds counts only; full results in object storage | etcd caps objects at ~1.5 MiB; large statuses slow every watcher |
| Integer counts instead of a float pass rate | Floats are discouraged in Kubernetes APIs |
| `maxRetriesPerShard` is `*int32` | With `omitempty`, a plain `0` would be dropped and replaced by the default |
| Status written once per reconcile as a merge patch with optimistic locking | Only sends changes; a concurrent write causes a Conflict and a clean retry instead of a lost update |
| One worker image containing Dafny, no separate verifier container | The worker needs network access for the model, and containers in a pod share one network, so a split adds parts without adding isolation. `dafny verify` doesn't execute the code; timeouts and resource limits cover the real risks |
| `taskType` per suite: `Implement` or `CompleteProof` | Keeps "can it write verified code" and "can it write proofs" as separate scores |
| Workers report through their pod's termination message; the operator copies it onto the Job as an annotation | No Kubernetes API access or storage client in the worker, no file reading in the operator. The annotation makes the result survive the pod being deleted. Full per-sample results go to an optional PVC (`--results-pvc`) |
| A shard's state is its latest attempt's state; a failed attempt with retries left counts as Pending | Retries need no separate code path: every Pending shard gets a Job with attempt number = attempts so far |
| `Job.backoffLimit: 0` | The operator does the retrying, one Job per attempt; Job-level retries would make attempts uncountable |
| Verifier errors (crash, timeout) fail the shard; wrong answers don't | An infrastructure failure is retried, never scored. A wrong answer is a result |
| `Implement` answers are the method body only, spliced into the problem | The model can't weaken the specification it is scored against |
| Repair loop: `maxTurns` (default 1) answers per sample, each after the verifier's feedback on the last | Measures, and records, repairing a proof from feedback, not only getting it right first time. Default 1 keeps single-shot runs unchanged |
| A sample's verdict is its last answer's; the session stops at the first verified answer | One clear outcome per sample. `solvedAtTurn` in the summary shows how much the repair turns added |
| Feedback is the verdict, the reason and the verifier's output (truncated to 4 KiB), plus what to reply with | The model sees what a person would see; the cap keeps tokens bounded |
| Sessions are stored as OpenAI-format `messages`, with problem ID, model and verifier version on each record | Usable as fine-tuning data as they are. Split training and test data by problem ID, never by session, so the same problem can't leak into both |
| Verifier request IDs include the turn (`abs.dfy/sample-0/turn-2`) | Every verification in a session is distinguishable in logs, caches and tests |
| Status counts are optional fields | Merge patches only send changed fields; a count that stays 0 would otherwise fail "required" validation |

### Worker contract

The operator configures workers through environment variables (names in
`internal/worker/config.go`): `MODEL_ENDPOINT`, `MODEL_NAME`, `MODEL_API_KEY`
(from a Secret), `RUN_NAME`, `SHARD`, `ATTEMPT`, `PROBLEM_IDS`, `PROBLEMS_DIR`
(the problems ConfigMap mounted at `/problems`), `SAMPLES_PER_PROBLEM`,
`MAX_TURNS`, `TASK_TYPE`, `LANGUAGE`, `VERIFIER_TIMEOUT`,
`VERIFIER_RESOURCE_LIMIT`, `RESULTS_DIR`, and `MODEL_TEMPERATURE` (from
`spec.model.temperature`: a number, or `none` to send no temperature).

The worker exits 0 when every sample got a verdict and writes a JSON summary
(`{"samples":N,"verified":M,"turns":T,"solvedAtTurn":{"1":…,"2":…},...}`,
under 4 KiB) to `/dev/termination-log`. It exits 1 on infrastructure failures,
which makes the operator retry the shard.

With a results volume, each shard attempt writes two files under
`<run>/`: `shard-NNN-attempt-N.json` (every sample, with all its attempts and
its transcript) and `shard-NNN-attempt-N.sessions.jsonl` (one session per
line, ready to filter into a fine-tuning set).

### Metrics

`evalrun_shards{namespace,run,state}`, `evalrun_samples{namespace,run,outcome}`,
`evalrun_pass_rate{namespace,run}` and `eval_verifier_duration_seconds{namespace}`
on the manager's metrics endpoint.

## Next steps

- Chaos tests in kind: `scripts/chaos.sh` (`make chaos`) is written but has not been run
- Results in object storage (S3/MinIO) instead of a PVC
- Per-turn counts in the `EvalRun` status (the workers already report `solvedAtTurn`)
- Structured verifier feedback (location, failing obligation) instead of raw output
- More tools than "verify" in a session, e.g. looking up lemmas or the current proof goals
- A TLA+ spec of the shard lifecycle: every problem gets exactly one recorded result, even across operator restarts
- A design doc (goals, non-goals, failure modes, trade-offs)
- A demo run against a real model, with results in this README

**Out of scope for now:** serving models (a `ModelServer` CRD managing vLLM).
The operator expects an existing OpenAI-compatible endpoint.
