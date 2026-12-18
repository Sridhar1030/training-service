# Image URL to use all building/pushing image targets
IMG ?= quay.io/opendatahub/odh-training-service-operator:odh-stable

# Namespace the operator is deployed to.
NAMESPACE ?= opendatahub
OPERATOR_CHART := charts/training-service-operator
HELM ?= helm

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
CONTAINER_TOOL ?= podman

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"}; /^[a-zA-Z_0-9-]+:.*##/ { printf "  %-35s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	$(CONTROLLER_GEN) rbac:roleName=manager-role crd webhook paths="./..." output:crd:artifacts:config=$(OPERATOR_CHART)/files/crds output:rbac:artifacts:config=$(OPERATOR_CHART)/files/rbac

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./..."

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: test
test: manifests generate fmt vet setup-envtest ## Run tests.
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" go test $$(go list ./... | grep -v /e2e | grep -v '/cmd$$' | grep -v '/test/') -coverprofile cover.out

##@ Live E2E
UV ?= uv
E2E_ARGS ?= tests/e2e/test_service.py::test_list_jobs tests/e2e/test_service.py::test_bearer_token_required \
 tests/e2e/test_algorithm_discovery.py::test_compact_catalog_matches_configured_runtime \
 tests/e2e/test_queues.py::test_queue_discovery tests/e2e/test_submissions.py
GO_E2E_ARGS ?=

.PHONY: test-e2e test-e2e-operator test-e2e-api test-e2e-disposable test-e2e-upgrade-pre test-e2e-upgrade-post
test-e2e: test-e2e-operator test-e2e-api ## Verify installed RHOAI foundation and submission API.

test-e2e-operator: ## Read-only checks of the installed module.
	TRAINING_SERVICE_E2E_MODE=installed go test ./test/e2e -v -count=1 -timeout 30m $(GO_E2E_ARGS)

test-e2e-api: ## Run existing pytest cases directly against the published endpoint.
	cd .. && $(UV) run --locked pytest --operator-api $(E2E_ARGS)

test-e2e-disposable: ## Destructive: standalone operator without a platform-managed singleton only.
	TRAINING_SERVICE_E2E_MODE=disposable go test ./test/e2e -v -count=1 -timeout 60m $(GO_E2E_ARGS)

test-e2e-upgrade-pre test-e2e-upgrade-post: test-e2e-upgrade-%: ## Read-only upgrade checks.
	TRAINING_SERVICE_E2E_MODE=$* go test ./test/e2e/upgrade/$* -v -count=1 -timeout 15m

.PHONY: lint
lint: golangci-lint ## Run golangci-lint linter
	$(GOLANGCI_LINT) run

.PHONY: lint-fix
lint-fix: golangci-lint ## Run golangci-lint linter and perform fixes
	$(GOLANGCI_LINT) run --fix

.PHONY: build
build: manifests generate fmt vet ## Build manager binary.
	go build -o bin/manager cmd/main.go

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./cmd/main.go --operand-chart-path=../charts/training-service $(ARGS)

.PHONY: docker-build
docker-build: ## Build the operator image with Podman.
	$(CONTAINER_TOOL) build -f $(CURDIR)/Dockerfile -t ${IMG} ..

.PHONY: docker-push
docker-push: ## Push the operator image with Podman.
	$(CONTAINER_TOOL) push ${IMG}

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests ## Render and install the module CRD using Helm.
	$(HELM) template training-service-operator $(OPERATOR_CHART) --namespace $(NAMESPACE) --show-only templates/crd.yaml | $(KUBECTL) apply -f -

.PHONY: uninstall
uninstall: manifests ## Explicitly remove the CRD after all TrainingService CRs have been deleted.
	@test -z "$$($(KUBECTL) get trainingservices.components.platform.opendatahub.io -o name)" || { echo "Delete TrainingService CRs and wait for cleanup first"; exit 1; }
	$(HELM) template training-service-operator $(OPERATOR_CHART) --namespace $(NAMESPACE) --show-only templates/crd.yaml | $(KUBECTL) delete --ignore-not-found=$(ignore-not-found) -f -

.PHONY: deploy
deploy: manifests ## Render and deploy the operator Helm chart; namespace must exist.
	$(HELM) template training-service-operator $(OPERATOR_CHART) --namespace $(NAMESPACE) --set-string image=$(IMG) | $(KUBECTL) apply -f -

.PHONY: undeploy
undeploy: ## Remove the operator Helm resources after module finalization; retain the CRD.
	@test -z "$$($(KUBECTL) get trainingservices.components.platform.opendatahub.io -o name)" || { echo "Delete TrainingService CRs and wait for cleanup first"; exit 1; }
	$(HELM) template training-service-operator $(OPERATOR_CHART) --namespace $(NAMESPACE) --set crds.install=false | $(KUBECTL) delete --ignore-not-found=$(ignore-not-found) -f -

.PHONY: helm-lint
helm-lint: manifests ## Validate both installation and operand charts.
	$(HELM) lint $(OPERATOR_CHART)
	$(HELM) lint ../charts/training-service

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

## Tool Binaries
KUBECTL ?= kubectl
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint

## Tool Versions
CONTROLLER_TOOLS_VERSION ?= v0.18.0
#ENVTEST_VERSION is the version of controller-runtime release branch to fetch the envtest setup script (i.e. release-0.20)
ENVTEST_VERSION ?= $(shell go list -m -f "{{ .Version }}" sigs.k8s.io/controller-runtime | awk -F'[v.]' '{printf "release-%d.%d", $$2, $$3}')
#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
ENVTEST_K8S_VERSION ?= 1.34.1
GOLANGCI_LINT_VERSION ?= v2.13.0

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	$(call go-install-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST in the local bin directory.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@$(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: $(ENVTEST) ## Download setup-envtest locally if necessary.
$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f $(1) || true ;\
GOBIN=$(LOCALBIN) go install $${package} ;\
mv $(1) $(1)-$(3) ;\
} ;\
ln -sf $(1)-$(3) $(1)
endef
