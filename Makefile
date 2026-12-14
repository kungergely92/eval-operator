# eval-operator: run all targets from the repository root.

# Image references. Point both at your own registry to build, push and deploy:
#   make docker-build docker-build-worker docker-push \
#        IMG=registry.example.com/evals/eval-operator:v0.1.0 \
#        WORKER_IMG=registry.example.com/evals/eval-worker:v0.1.0
IMG ?= eval-operator:dev
WORKER_IMG ?= eval-worker:dev

# Platform for the operator image. Most cluster nodes are linux/amd64, also
# when you build on an Apple Silicon Mac. For a local kind cluster on an arm64
# Mac, PLATFORM=linux/arm64 avoids emulation. Set PLATFORM= to build for the
# machine you're on. The worker image is always linux/amd64 (Dafny ships x64
# Linux builds only).
PLATFORM ?= linux/amd64

# If Docker's daemon uses a proxy (Docker Desktop can be set up that way),
# build containers must use it too, or apt and `go mod download` can't reach
# the internet. Taken from `docker info` by default; set DOCKER_PROXY= to turn
# it off, or to another URL.
DOCKER_PROXY ?= $(shell docker info --format '{{.HTTPSProxy}}' 2>/dev/null)
# docker info prints it without a scheme, which apt doesn't accept.
DOCKER_PROXY_URL = $(if $(findstring ://,$(DOCKER_PROXY)),$(DOCKER_PROXY),http://$(DOCKER_PROXY))
DOCKER_BUILD_ARGS ?= $(if $(DOCKER_PROXY),$(foreach v,HTTP_PROXY HTTPS_PROXY http_proxy https_proxy,--build-arg $(v)=$(DOCKER_PROXY_URL)))

CHART ?= charts/eval-operator

LOCALBIN ?= $(shell pwd)/bin
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
SETUP_ENVTEST ?= $(LOCALBIN)/setup-envtest

# controller-tools and envtest track Kubernetes versions. These match
# controller-runtime v0.23 / k8s v0.35 in go.mod. If `make generate` fails,
# check the controller-tools release notes for the version that matches.
CONTROLLER_TOOLS_VERSION ?= v0.20.0
ENVTEST_VERSION ?= release-0.23
ENVTEST_K8S_VERSION ?= 1.35.x

SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

.PHONY: help
help: ## Display this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: generate
generate: controller-gen ## Generate DeepCopy methods for the API types
	$(CONTROLLER_GEN) object paths="./api/..."

.PHONY: manifests
manifests: controller-gen ## Generate CRDs and RBAC from the kubebuilder markers (also into the Helm chart)
	$(CONTROLLER_GEN) rbac:roleName=eval-operator-manager-role crd paths="./..." \
		output:crd:artifacts:config=config/crd/bases \
		output:rbac:artifacts:config=config/rbac
	cp config/crd/bases/*.yaml $(CHART)/crds/
	cp config/rbac/role.yaml $(CHART)/files/manager-role.yaml

.PHONY: fmt
fmt: ## Run go fmt
	go fmt ./...

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: test
test: manifests generate fmt vet setup-envtest ## Run unit and envtest tests
	KUBEBUILDER_ASSETS="$$($(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" \
		go test ./... -coverprofile cover.out

.PHONY: test-plan
test-plan: ## Run only the shard planning tests (fast, no envtest)
	go test ./internal/plan/ -v

.PHONY: lint
lint: ## Run golangci-lint
	golangci-lint run ./...

##@ Build and run

.PHONY: build
build: generate fmt vet ## Build the manager binary
	go build -o bin/manager ./cmd

.PHONY: run
run: manifests generate fmt vet ## Run the controller locally against your current kube context
	go run ./cmd

.PHONY: docker-build
docker-build: ## Build the operator image as $(IMG) (context: the repository root)
	docker build $(DOCKER_BUILD_ARGS) $(if $(PLATFORM),--platform $(PLATFORM)) -f Dockerfile -t $(IMG) .

.PHONY: docker-build-worker
docker-build-worker: ## Build the worker image as $(WORKER_IMG) (worker + Dafny + fake model)
	docker build $(DOCKER_BUILD_ARGS) --platform linux/amd64 -f Dockerfile.worker -t $(WORKER_IMG) .

.PHONY: docker-push
docker-push: ## Push both images ($(IMG) and $(WORKER_IMG)) to their registry
	docker push $(IMG)
	docker push $(WORKER_IMG)

.PHONY: build-worker
build-worker: fmt vet ## Build the worker and fake-model binaries
	go build -o bin/worker ./cmd/worker
	go build -o bin/fake-model ./cmd/fake-model

.PHONY: chaos
chaos: ## Chaos test (kind, or CLUSTER_TOOL=minikube): kill pods mid-run, check exact counts
	scripts/chaos.sh

.PHONY: kind-load
kind-load: ## Load both images into a local kind cluster
	kind load docker-image $(IMG) $(WORKER_IMG)

.PHONY: minikube-load
minikube-load: ## Load both images into minikube
	minikube image load --overwrite=true $(IMG) $(WORKER_IMG)

##@ Deployment

.PHONY: install
install: manifests ## Install the CRDs into the current cluster
	kubectl apply -f config/crd/bases

.PHONY: uninstall
uninstall: manifests ## Remove the CRDs (deletes all EvalRuns and EvalSuites!)
	kubectl delete -f config/crd/bases --ignore-not-found

.PHONY: deploy
deploy: manifests ## Deploy the operator into the current cluster, running $(IMG)
	kubectl apply -f config/crd/bases -f config/rbac
	sed 's|image: eval-operator:dev|image: $(IMG)|' config/manager/manager.yaml | kubectl apply -f -

.PHONY: undeploy
undeploy: ## Remove the operator (keeps the CRDs and your EvalRuns)
	kubectl delete -f config/manager -f config/rbac --ignore-not-found

.PHONY: samples
samples: ## Apply the sample problems, suite, results PVC and run (current namespace)
	kubectl apply -f config/samples/problems.yaml -f config/samples/proof-problems.yaml \
		-f config/samples/evalsuite.yaml -f config/samples/results-pvc.yaml
	sed 's|workerImage: eval-worker:dev|workerImage: $(WORKER_IMG)|' config/samples/evalrun.yaml | kubectl apply -f -

##@ Helm

.PHONY: helm-lint
helm-lint: manifests ## Lint the chart and render it with the fake model and an EvalRun
	helm lint $(CHART) --set fakeModel.enabled=true --set evalRun.enabled=true
	helm template evals $(CHART) --set fakeModel.enabled=true --set evalRun.enabled=true > /dev/null

.PHONY: helm-install
helm-install: manifests ## Install the chart as release "evals" in namespace "evals" (pass HELM_ARGS="--set ...")
	helm upgrade --install evals $(CHART) -n evals --create-namespace $(HELM_ARGS)

.PHONY: helm-package
helm-package: manifests ## Package the chart into bin/
	helm package $(CHART) -d $(LOCALBIN)

##@ Tools

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN)
$(CONTROLLER_GEN): | $(LOCALBIN)
	GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

.PHONY: setup-envtest
setup-envtest: $(SETUP_ENVTEST)
$(SETUP_ENVTEST): | $(LOCALBIN)
	GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(ENVTEST_VERSION)

$(LOCALBIN):
	mkdir -p $(LOCALBIN)