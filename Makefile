IMG ?= ghcr.io/buljic/research-job-operator:latest
KIND_CLUSTER ?= research-job-operator
CERT_MANAGER_VERSION ?= v1.16.3
GO_CACHE_DIR ?= $(CURDIR)/.gocache
KIND_NODE_IMAGE ?= kindest/node:v1.32.2

.PHONY: all
all: test

.PHONY: manifests
manifests: controller-gen
	$(GO_ENV) "$(CONTROLLER_GEN)" crd paths=./api/v1alpha1 output:crd:artifacts:config=config/crd/bases
	$(GO_ENV) "$(CONTROLLER_GEN)" rbac:roleName=research-job-operator-manager-role paths=./internal/controller output:rbac:artifacts:config=config/rbac
	$(GO_ENV) "$(CONTROLLER_GEN)" webhook paths=./api/v1alpha1 output:artifacts:config=config/webhook

.PHONY: generate
generate: controller-gen
	$(GO_ENV) "$(CONTROLLER_GEN)" object:headerFile="hack/boilerplate.go.txt" paths=./api/v1alpha1

.PHONY: fmt
fmt:
	go fmt ./...

.PHONY: vet
vet:
	$(GO_ENV) go vet ./...

.PHONY: test
test: fmt vet
	$(GO_ENV) go test ./...

.PHONY: kind-up
kind-up:
	kind create cluster --name $(KIND_CLUSTER)

.PHONY: install
install: manifests
	kubectl apply -k config/crd

.PHONY: install-cert-manager
install-cert-manager:
	kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/$(CERT_MANAGER_VERSION)/cert-manager.yaml

.PHONY: deploy
deploy: manifests
	kubectl apply -k config/default

.PHONY: undeploy
undeploy:
	kubectl delete -k config/default --ignore-not-found=true

.PHONY: docker-build
docker-build:
	docker build -t $(IMG) .

.PHONY: docker-push
docker-push:
	docker push $(IMG)

.PHONY: demo-success
demo-success:
	kubectl apply -f examples/success.yaml

.PHONY: demo-failure
demo-failure:
	kubectl apply -f examples/failure.yaml

.PHONY: demo-timeout
demo-timeout:
	kubectl apply -f examples/timeout.yaml

.PHONY: demo-parallel
demo-parallel:
	kubectl apply -f examples/parallel-run.yaml

.PHONY: demo-minio
demo-minio:
	kubectl apply -f examples/minio.yaml

.PHONY: demo-artifact
demo-artifact:
	kubectl apply -f examples/artifact-upload.yaml

.PHONY: e2e-kind
e2e-kind:
	$(POWERSHELL) -NoProfile -ExecutionPolicy Bypass -File scripts/e2e-kind.ps1 -ClusterName $(KIND_CLUSTER) -Image $(IMG) -CertManagerVersion $(CERT_MANAGER_VERSION) -NodeImage $(KIND_NODE_IMAGE)

GOPATH ?= $(shell go env GOPATH)
ifeq ($(OS),Windows_NT)
CONTROLLER_GEN ?= $(GOPATH)/bin/controller-gen.exe
GO_ENV ?= set GOCACHE=$(GO_CACHE_DIR)&&
POWERSHELL ?= powershell
else
CONTROLLER_GEN ?= $(GOPATH)/bin/controller-gen
GO_ENV ?= GOCACHE="$(GO_CACHE_DIR)"
POWERSHELL ?= pwsh
endif
CONTROLLER_TOOLS_VERSION ?= v0.17.1

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN)
$(CONTROLLER_GEN):
	$(GO_ENV) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)
