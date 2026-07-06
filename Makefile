.DEFAULT_GOAL := build
.PHONY: tag agent build clean push controller-gen manifests generate

BASE_IMAGE ?= gcr.io/distroless/base-debian13:latest
NAME ?= container-rootfs-quota
ARCH ?= amd64
VARIANT ?=
VERSION ?= v1.0
TIMESTAMP := $(shell date '+%Y%m%d%H%M')
TAG ?= $(VERSION)$(shell test "$(ARCH)" != amd64 && echo "-$(ARCH)" || true)$(shell test ! -z $(VARIANT) && echo "-$(VARIANT)" || true)-$(TIMESTAMP)
DEBUG ?= false
REPO ?= registry.example.com/paas/$(NAME)
DOCKERFILE ?= Dockerfile
CONTAINER_CLI ?= docker


ifeq "$(DEBUG)" "false"
LD_FLAGS ?= -w -s
else
GC_FLAGS ?= -gcflags \"all=-N -l\"
endif

tag:
	@echo "TAG=$(TAG)"

clean:
	docker images '$(REPO)*' --format='{{ .Repository }}:{{ .Tag }}' | xargs docker rmi

push:
	docker images --filter=reference="$(REPO)*" --format="{{ .Repository }}:{{ .Tag }}" | xargs -L1 docker push

agent:
	$(CONTAINER_CLI) build --no-cache --platform linux/$(ARCH) \
	--build-arg HTTP_PROXY=$HTTP_PROXY \
	--build-arg HTTPS_PROXY=$HTTPS_PROXY \
	--build-arg BASE_IMAGE="$(BASE_IMAGE)" \
	--build-arg LD_FLAGS="$(LD_FLAGS)" \
	--build-arg GC_FLAGS="$(GC_FLAGS)" \
	--build-arg ARCH="$(ARCH)" \
	--build-arg VARIANT="$(VARIANT)" \
	-t $(REPO):$(TAG) -f $(DOCKERFILE) .

build: agent

LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
CONTROLLER_TOOLS_VERSION ?= v0.20.1

$(CONTROLLER_GEN): $(LOCALBIN)
	test -s $(LOCALBIN)/controller-gen && $(LOCALBIN)/controller-gen --version | grep -q $(CONTROLLER_TOOLS_VERSION) || \
	GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

controller-gen: $(CONTROLLER_GEN)

manifests: controller-gen
	$(CONTROLLER_GEN) rbac:roleName=container-rootfs-quota crd paths=./pkg/api/v1alpha1 output:crd:artifacts:config=charts/container-rootfs-quota/templates

generate: controller-gen
	$(CONTROLLER_GEN) object:headerFile=boilerplate.go.txt paths=./pkg/api/v1alpha1
ifeq ($(OS),Windows_NT)
# applyconfiguration-gen mangles generated import paths with the OS path separator on Windows
# and fails its final gofmt step; the warnings/error are expected and the files are repaired by
# hack/fix-applyconfiguration. See the "Regenerate code" section in README.md.
	-$(CONTROLLER_GEN) applyconfiguration:headerFile=boilerplate.go.txt paths=./pkg/api/v1alpha1
	go run ./hack/fix-applyconfiguration
else
	$(CONTROLLER_GEN) applyconfiguration:headerFile=boilerplate.go.txt paths=./pkg/api/v1alpha1
endif
