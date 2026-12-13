GO ?= go
GOFMT ?= gofmt
GOLANGCI_LINT ?= golangci-lint
PKG ?= ./...
MAIN := ./cmd/server
BINARY := ./bin/egg-service
BUILD_FLAGS ?= -trimpath -ldflags="-s -w"

.DEFAULT_GOAL := help

.PHONY: bench bench-ws
.PHONY: help run go-run build fmt fmt-check vet test race test-race lint tidy tidy-check verify check clean docker-up docker-down docker-logs

help: ## Show available targets
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make <target>\n\nTargets:\n"} /^[a-zA-Z0-9_-]+:.*##/ {printf "  %-14s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

run: ## Run the server locally
	$(GO) run $(MAIN)

go-run: run

build: ## Build ./bin/egg-service
	@mkdir -p ./bin
	$(GO) build $(BUILD_FLAGS) -o $(BINARY) $(MAIN)

fmt: ## Format Go source files
	@find . -type f -name '*.go' -not -path './vendor/*' -not -path './.git/*' -exec $(GOFMT) -w {} +

fmt-check: ## Fail if Go source files are not formatted
	@unformatted="$$(find . -type f -name '*.go' -not -path './vendor/*' -not -path './.git/*' -exec $(GOFMT) -l {} +)" || exit $$?; \
	if [ -n "$$unformatted" ]; then \
		printf '%s\n%s\n' "Go files need formatting:" "$$unformatted"; \
		exit 1; \
	fi

vet: ## Run go vet
	$(GO) vet $(PKG)

test: ## Run tests
	$(GO) test $(PKG)

bench: ## Benchmark presence, queue delivery and Redis leaderboard reads
	$(GO) test -run '^$$' -bench '^BenchmarkHub_Presence$$' -benchmem -benchtime=300ms -count=3 ./internal/ws
	$(GO) test -run '^$$' -bench '^BenchmarkHub_Broadcast$$' -benchmem -benchtime=10000x ./internal/ws
	$(GO) test -run '^$$' -bench '^BenchmarkGetLeaderboard$$' -benchmem -benchtime=300ms ./internal/store

bench-ws: ## Measure delivery to 10, 100 and 500 real WebSocket clients on loopback
	$(GO) test -run '^$$' -bench '^BenchmarkWebSocketDelivery$$' -benchtime=500x -timeout=2m ./internal/ws

race: ## Run tests with the race detector
	$(GO) test -race $(PKG)

test-race: race

lint: ## Run golangci-lint; fail if it is not installed
	@command -v "$(GOLANGCI_LINT)" >/dev/null 2>&1 || { \
		printf '%s\n' "$(GOLANGCI_LINT) is required for make lint" >&2; \
		exit 127; \
	}
	$(GOLANGCI_LINT) run --fix=false $(PKG)

tidy: ## Clean up go.mod and go.sum
	$(GO) mod tidy

tidy-check: ## Fail if go.mod or go.sum need tidying
	$(GO) mod tidy -diff

verify: ## Verify downloaded module checksums
	$(GO) mod verify

check: fmt-check tidy-check verify vet test ## Run standard non-mutating checks

clean: ## Remove only the server binary built by make build
	@rm -f -- ./bin/egg-service

docker-up: ## Start local dependencies and service
	docker compose up -d --build

docker-down: ## Stop local compose stack
	docker compose down

docker-logs: ## Follow backend logs
	docker compose logs -f backend
