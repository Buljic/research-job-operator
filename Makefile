IMG ?= ghcr.io/buljic/research-job-operator:latest
KIND_CLUSTER ?= research-job-operator

.PHONY: all
all: test

.PHONY: manifests
manifests: controller-gen
	"$(CONTROLLER_GEN)" crd paths=./api/v1alpha1 output:crd:artifacts:config=config/crd/bases
	"$(CONTROLLER_GEN)" rbac:roleName=research-job-operator-manager-role paths=./internal/controller output:rbac:artifacts:config=config/rbac

.PHONY: generate
generate: controller-gen
	"$(CONTROLLER_GEN)" object:headerFile="hack/boilerplate.go.txt" paths=./api/v1alpha1

.PHONY: fmt
fmt:
	go fmt ./...

.PHONY: vet
vet:
	go vet ./...

.PHONY: test
test: fmt vet
	go test ./...

.PHONY: kind-up
kind-up:
	kind create cluster --name $(KIND_CLUSTER)

.PHONY: install
install: manifests
	kubectl apply -k config/crd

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

GOPATH ?= $(shell go env GOPATH)
CONTROLLER_GEN ?= $(GOPATH)/bin/controller-gen.exe
CONTROLLER_TOOLS_VERSION ?= v0.17.1

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN)
$(CONTROLLER_GEN):
	go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)
