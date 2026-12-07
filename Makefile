.DEFAULT_GOAL := help

.PHONY: build check clean fmt lint test tidy vet help

build: ## Build binaries into bin/
	go build -o bin/ ./cmd/...

check: vet lint test ## Run vet, lint and test

clean: ## Remove bin/
	rm -rf bin/

fmt: ## Format code (gofmt, goimports)
	golangci-lint fmt

lint: ## Run golangci-lint
	golangci-lint run

test: ## Run tests with the race detector
	go test -race ./...

tidy: ## Tidy go.mod and go.sum
	go mod tidy

vet: ## Run go vet
	go vet ./...

help: ## Show this help
	@echo 'Usage: make <target>'
	@echo ''
	@grep -E '^[a-z]+:.*## ' $(MAKEFILE_LIST) | sort | awk -F ':.*## ' '{ printf "  %-8s%s\n", $$1, $$2 }'
