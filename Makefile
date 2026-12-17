BINARY ?= bin/mcp-auth-proxy
IMG ?= quay.io/openstack-k8s-operators/mcp-auth-proxy:latest
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

CONTAINER_TOOL ?= podman

GO_DIRS := cmd pkg

.PHONY: all build test vet fmt fmt-check tidy tidy-check vulncheck image image-push clean

all: fmt-check vet test build

build:
	CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o $(BINARY) ./cmd/mcp-auth-proxy

test:
	go test -count=1 -race ./...

vet:
	go vet ./...

fmt:
	gofmt -s -w $(GO_DIRS)

fmt-check:
	@unformatted=$$(gofmt -s -l $(GO_DIRS)); \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted Go files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

tidy:
	go mod tidy

tidy-check: tidy
	git diff --exit-code go.mod $(wildcard go.sum)

vulncheck:
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

image:
	$(CONTAINER_TOOL) build --build-arg PROXY_VERSION=$(VERSION) -f Dockerfile -t $(IMG) .

image-push:
	$(CONTAINER_TOOL) push $(IMG)

clean:
	rm -rf bin/
