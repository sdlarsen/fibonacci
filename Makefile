CONTAINER_ENGINE ?= podman
VERSION          ?= dev
IMAGE            ?= fibonacci:$(VERSION)
BIN              := bin/fibonacci

.PHONY: help build test test-race vet lint check run-local run-proxy image clean

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

build: ## Build static Linux binary
	@mkdir -p $(dir $(BIN))
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o $(BIN) ./cmd/fibonacci

test: ## Run unit and integration tests
	go test -count=1 ./...

test-race: ## Run tests with race detector and coverage
	go test -race -count=1 -cover ./...

vet: ## Run go vet
	go vet ./...

lint: ## Run golangci-lint
	golangci-lint run ./...

check: vet lint test-race ## Run vet, lint, and race-enabled tests

run-local: ## Run service locally with auth disabled (dev only)
	go run ./cmd/fibonacci --auth-disabled --log-format=text

run-proxy: ## Run service locally trusting loopback proxy headers
	go run ./cmd/fibonacci --trusted-proxy-cidrs=127.0.0.1/32,::1/128

image: ## Build scratch container image from Containerfile
	$(CONTAINER_ENGINE) build -f Containerfile --build-arg VERSION=$(VERSION) -t $(IMAGE) .

clean: ## Remove build artifacts
	rm -rf bin/ coverage.out
