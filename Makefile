.DEFAULT_GOAL := help

.PHONY: build check clean db fmt install lint sqlc test test-all test-db tidy vet help

TEST_DATABASE_URL ?= postgres://benchwatch:benchwatch@localhost:5432/benchwatch?sslmode=disable
# Packages whose tests need PostgreSQL.
DB_PACKAGES = ./internal/store/... ./internal/queue/... ./internal/httpapi/... ./cmd/worker/... ./cmd/api/...

build: ## Build binaries into bin/
	go build -o bin/ ./cmd/...

check: vet lint test ## Run vet, lint and test

clean: ## Remove bin/
	rm -rf bin/

db: ## Start PostgreSQL in Docker and wait until it is ready
	docker compose up -d --wait db

fmt: ## Format code (gofmt, goimports)
	golangci-lint fmt

install: ## Install Go, golangci-lint, sqlc and Docker (Fedora, WSL included)
	bash scripts/install.sh

lint: ## Run golangci-lint
	golangci-lint run

sqlc: ## Generate the Go code of the SQL queries
	sqlc generate

test: ## Run tests with the race detector
	go test -race ./...

test-all: db vet lint ## Start PostgreSQL, then run vet, lint and every test
	BENCHWATCH_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race -count=1 ./...

test-db: ## Run the database tests against the PostgreSQL of make db
	BENCHWATCH_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race -count=1 $(DB_PACKAGES)

tidy: ## Tidy go.mod and go.sum
	go mod tidy

vet: ## Run go vet
	go vet ./...

help: ## Show this help
	@echo 'Usage: make <target>'
	@echo ''
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | sort | awk -F ':.*## ' '{ printf "  %-10s%s\n", $$1, $$2 }'
