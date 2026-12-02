SHELL := /usr/bin/env bash -euo pipefail -c

BINARY_NAME ?= terraform-mcp-server
VERSION ?= $(if $(shell printenv VERSION),$(shell printenv VERSION),dev)

GO=go
DOCKER=docker

TARGET_DIR ?= $(CURDIR)/dist
LOADTEST_ENDPOINT ?= http://localhost:8080/mcp
LOADTEST_WORKERS ?= 2
LOADTEST_QPS ?= 2
LOADTEST_DURATION ?= 30s
LOADTEST_FLAGS ?=

# Build flags
LDFLAGS=-ldflags="-s -w"

.PHONY: all build crt-build test test-e2e test-e2e-official-public-registry test-security clean deps docker-build run-http run-http-secure docker-run-http loadtest test-http test-hcpt cleanup-test-containers update-server-json-version help

# Default target
all: build

# Build the binary
# Get local ARCH; on Intel Mac, 'uname -m' returns x86_64 which we turn into amd64.
# Not using 'go env GOOS/GOARCH' here so 'make docker' will work without local Go install.
# Always use CGO_ENABLED=0 to ensure a statically linked binary is built
ARCH     = $(shell A=$$(uname -m); [ $$A = x86_64 ] && A=amd64; echo $$A)
OS       = $(shell uname | tr [[:upper:]] [[:lower:]])
build:
	CGO_ENABLED=0 GOARCH=$(ARCH) GOOS=$(OS) $(GO) build $(LDFLAGS) -o bin/$(BINARY_NAME) ./cmd/terraform-mcp-server

crt-build:
	@mkdir -p $(TARGET_DIR)
	@$(CURDIR)/scripts/crt-build.sh build
	@cp $(CURDIR)/LICENSE $(TARGET_DIR)/LICENSE.txt

# Run tests
test:
	$(GO) test -v ./...

# Run e2e tests
test-e2e:
	@trap '$(MAKE) cleanup-test-containers' EXIT; $(GO) test -v --tags e2e ./e2e

# Run public registry tool e2e tests against the official SDK over Stdio and HTTP excluding CORS tests.
test-e2e-official-public-registry:
	@trap '$(MAKE) cleanup-test-containers' EXIT; TF_X_OFFICIAL_SDK_ENABLED=true $(GO) test -v --tags e2e ./e2e -run '.*/(Stdio|HTTP)$$'

# Run hcpt tests
# Usage: make test-hcpt RUN=TestWorkspace
test-hcpt:
	$(GO) test -v -count=1 ./test/terraform/... -run "$(RUN)"

# Clean build artifacts
clean:
	rm -f bin/$(BINARY_NAME)
	$(GO) clean

# Download dependencies
deps:
	$(GO) mod download

# Build docker image
docker-build:
	$(DOCKER) build --build-arg VERSION=$(VERSION) -t $(BINARY_NAME):$(VERSION) .

# Run HTTP server locally
run-http:
	bin/$(BINARY_NAME) http --transport-port 8080 --transport-host 0.0.0.0

# Run HTTP server with security settings
run-http-secure:
	MCP_ALLOWED_ORIGINS="http://localhost:3000,https://example.com" MCP_CORS_MODE="development" bin/$(BINARY_NAME) http --transport-port 8080 --transport-host 0.0.0.0

# Run HTTP server in Docker
docker-run-http:
	$(DOCKER) run -p 8080:8080 --rm $(BINARY_NAME):$(VERSION) http --transport-port 8080 --transport-host 0.0.0.0

# Run a load test against an existing StreamableHTTP server
# Usage: make loadtest LOADTEST_WORKERS=20 LOADTEST_QPS=5 LOADTEST_DURATION=2m LOADTEST_FLAGS="-v"
loadtest:
	$(GO) run ./cmd/loadtest -workers=$(LOADTEST_WORKERS) -qps=$(LOADTEST_QPS) -duration=$(LOADTEST_DURATION) $(LOADTEST_FLAGS) "$(LOADTEST_ENDPOINT)"

# Synchronise server.json version fields with version/VERSION
update-json-version:
	@VERSION_FILE="$(CURDIR)/version/VERSION"; \
	SERVER_JSON="$(CURDIR)/server.json"; \
	"$(CURDIR)/scripts/update-json-version.sh" "$$SERVER_JSON" "$$VERSION_FILE"


# Synchronise gemini-extension.json version fields with version/VERSION
update-gemini-version:
	@VERSION_FILE="$(CURDIR)/version/VERSION"; \
	SERVER_JSON="$(CURDIR)/gemini-extension.json"; \
	"$(CURDIR)/scripts/update-json-version.sh" "$$SERVER_JSON" "$$VERSION_FILE"

# Test HTTP endpoint
test-http:
	@echo "Testing StreamableHTTP server health endpoint..."
	@curl -f http://localhost:8080/health || echo "Health check failed - make sure server is running with 'make run-http'"
	@echo "StreamableHTTP MCP endpoint available at: http://localhost:8080/mcp"

# Run security tests
test-security:
	$(GO) test ./cmd/terraform-mcp-server -v -run "TestIs|TestLoad|TestSecurity|TestOptions"

# Run docker container
# docker-run:
# 	$(DOCKER) run -it --rm $(BINARY_NAME):$(VERSION)

# Clean up test containers
cleanup-test-containers:
	@echo "Cleaning up test containers..."
	@$(DOCKER) ps -q --filter "ancestor=$(BINARY_NAME):test-e2e" | xargs -r $(DOCKER) stop
	@$(DOCKER) ps -aq --filter "ancestor=$(BINARY_NAME):test-e2e" | xargs -r $(DOCKER) rm
	@echo "Test container cleanup complete"

# Show help
help:
	@echo "Available targets:"
	@echo "  all                     - Build the binary (default)"
	@echo "  build                   - Build the binary"
	@echo "  crt-build               - Build using crt-build script"
	@echo "  test                    - Run all tests"
	@echo "  test-e2e                - Run end-to-end tests"
	@echo "  test-e2e-official-public-registry - Run public registry e2e tests against the official SDK over Stdio and HTTP"
	@echo "  test-hcpt               - Run hcpt tests (optional: RUN=<pattern> to filter tests)"
	@echo "  test-security           - Run security-related tests"
	@echo "  test-http               - Test StreamableHTTP health endpoint"
	@echo "  clean                   - Remove build artifacts"
	@echo "  deps                    - Download dependencies"
	@echo "  docker-build            - Build docker image"
	@echo "  run-http                - Run StreamableHTTP server locally on port 8080"
	@echo "  run-http-secure         - Run StreamableHTTP server with security settings"
	@echo "  docker-run-http         - Run StreamableHTTP server in Docker on port 8080"
	@echo "  loadtest                - Run a load test (optional: LOADTEST_ENDPOINT, LOADTEST_WORKERS, LOADTEST_QPS, LOADTEST_DURATION, LOADTEST_FLAGS)"
	@echo "  update-json-version     - Update server.json to match version/VERSION"
	@echo "  update-gemini-version   - Update gemini-extension.json to match version/VERSION"
	@echo "  cleanup-test-containers - Stop and remove all test containers"
	@echo "  help                    - Show this help message"
