.PHONY: build build-web check-web build-server build-panda build-proxy install install-server install-panda install-proxy test lint clean docker docker-push run studio help setup-hooks govulncheck generate sync-specs

# Build variables
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
GIT_COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_TIME ?= $(shell date -u '+%Y-%m-%d_%H:%M:%S')
LDFLAGS := -s -w \
	-X github.com/ethpandaops/panda/internal/version.Version=$(VERSION) \
	-X github.com/ethpandaops/panda/internal/version.GitCommit=$(GIT_COMMIT) \
	-X github.com/ethpandaops/panda/internal/version.BuildTime=$(BUILD_TIME)

# Docker variables
DOCKER_IMAGE ?= ethpandaops/panda
DOCKER_TAG ?= $(VERSION)

# Go variables
GOBIN ?= $(shell go env GOPATH)/bin

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}'

build: build-server build-panda ## Build primary binaries (panda-server + panda)

build-server: ## Build the server binary
	go build -ldflags "$(LDFLAGS)" -o panda-server ./cmd/server

build-panda: ## Build the CLI binary
	go build -ldflags "$(LDFLAGS)" -o panda ./cmd/panda

build-web: ## Build the hosted web app into web/dist (embedded by the server)
	cd web && pnpm install --frozen-lockfile && pnpm build

check-web: ## Fail unless the web app is built into web/dist
	@test -f web/dist/index.html || { echo "web/dist is missing, run make build-web first" >&2; exit 1; }

build-proxy: ## Build the standalone proxy binary
	go build -ldflags "$(LDFLAGS)" -o panda-proxy ./cmd/proxy

build-linux: ## Build for Linux (amd64)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o panda-server-linux-amd64 ./cmd/server

test: ## Run tests
	go test -race -v ./...

test-coverage: ## Run tests with coverage
	go test -race -coverprofile=coverage.out -covermode=atomic ./...
	go tool cover -html=coverage.out -o coverage.html

lint: ## Run linters
	@which golangci-lint > /dev/null || (echo "Installing golangci-lint v2..." && go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest)
	golangci-lint run ./...
	./scripts/lint-structure.sh

lint-fix: ## Run linters and fix issues
	golangci-lint run --fix ./...

fmt: ## Format code
	go fmt ./...
	gofmt -s -w .

vet: ## Run go vet
	go vet ./...

generate: ## Generate the devnet service commands and operations from specs/
	go run ./modules/devnet/gen

sync-specs: ## Download the upstream devnet service specs pinned in specs/services.yaml, then generate
	go run ./modules/devnet/gen -sync

govulncheck: ## Scan for reachable vulnerabilities (allowlist in scripts/govulncheck.sh)
	./scripts/govulncheck.sh

tidy: ## Run go mod tidy
	go mod tidy

clean: ## Clean build artifacts
	rm -f panda-server .panda-server-bin panda panda-proxy panda-server-linux-amd64
	rm -f coverage.out coverage.html

docker: ## Build Docker image
	docker build \
		--build-arg VERSION=$(VERSION) \
		--build-arg GIT_COMMIT=$(GIT_COMMIT) \
		--build-arg BUILD_TIME=$(BUILD_TIME) \
		-t $(DOCKER_IMAGE):$(DOCKER_TAG) \
		-t $(DOCKER_IMAGE):latest \
		.

docker-push: docker ## Push Docker image
	docker push $(DOCKER_IMAGE):$(DOCKER_TAG)
	docker push $(DOCKER_IMAGE):latest

run: build-server ## Run the server
	./panda-server serve

studio: ## Run panda case studio (eval-case minting + codex fix dispatch UI)
	cd tests/eval && uv sync --group studio -q && uv run --group studio python -m studio

run-docker: docker ## Run with docker compose
	docker compose up -d

stop-docker: ## Stop docker compose services
	docker compose down

logs: ## View docker compose logs
	docker compose logs -f panda-server

install: install-server install-panda ## Install primary binaries to GOBIN

install-server: ## Install the server binary to GOBIN
	@mkdir -p $(GOBIN)
	go build -ldflags "$(LDFLAGS)" -o $(GOBIN)/panda-server ./cmd/server

install-panda: ## Install the CLI binary to GOBIN
	@mkdir -p $(GOBIN)
	go build -ldflags "$(LDFLAGS)" -o $(GOBIN)/panda ./cmd/panda

install-proxy: ## Install the standalone proxy binary to GOBIN
	@mkdir -p $(GOBIN)
	go build -ldflags "$(LDFLAGS)" -o $(GOBIN)/panda-proxy ./cmd/proxy

setup-hooks: ## Install git pre-commit hooks
	git config core.hooksPath .githooks
	@echo "Git hooks configured to use .githooks/"

version: ## Show version info
	@echo "Version:    $(VERSION)"
	@echo "Git Commit: $(GIT_COMMIT)"
	@echo "Build Time: $(BUILD_TIME)"

