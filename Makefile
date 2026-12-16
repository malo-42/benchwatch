.DEFAULT_GOAL := help

.PHONY: build check clean db dist down fmt images install lint node-check sqlc test test-all test-db tidy up vet web web-check web-dev help

# The version of make dist: the tag of the current commit by default.
VERSION ?= $(shell git describe --tags --exact-match 2>/dev/null)
TEST_DATABASE_URL ?= postgres://benchwatch:benchwatch@localhost:5432/benchwatch?sslmode=disable
# Packages whose tests need PostgreSQL.
DB_PACKAGES = ./internal/store/... ./internal/queue/... ./internal/httpapi/... ./cmd/worker/... ./cmd/api/...

build: ## Build binaries into bin/
	go build -o bin/ ./cmd/...

check: vet lint test ## Run vet, lint and test

clean: ## Remove bin/ and dist/
	rm -rf bin/ dist/

db: ## Start PostgreSQL in Docker and wait until it is ready
	docker compose up -d --wait db

dist: ## Build the archives of bw and the notes of a release into dist/ (VERSION=v1.2.3)
	bash scripts/dist.sh '$(VERSION)'

down: ## Stop the services of docker compose; the data stays
	docker compose down

fmt: ## Format code (gofmt, goimports)
	golangci-lint fmt

images: ## Build the Docker images of the API and the worker
	docker build --target api -t benchwatch-api .
	docker build --target worker -t benchwatch-worker .

install: ## Install Go, golangci-lint, sqlc, Node.js and Docker (Fedora, WSL included)
	bash scripts/install.sh

lint: ## Run golangci-lint
	golangci-lint run

sqlc: ## Generate the Go code of the SQL queries
	sqlc generate

test: ## Run tests with the race detector
	go test -race ./...

test-all: db vet lint web-check ## Start PostgreSQL, then run vet, lint, the checks of the dashboard and every test
	BENCHWATCH_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race -count=1 ./...

test-db: ## Run the database tests against the PostgreSQL of make db
	BENCHWATCH_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race -count=1 $(DB_PACKAGES)

tidy: ## Tidy go.mod and go.sum
	go mod tidy

up: ## Build and start PostgreSQL, the API and the worker with docker compose, and wait until they are ready
	docker compose up -d --build --wait

vet: ## Run go vet
	go vet ./...

# The node and npm of the PATH must be those of Linux, not those of Windows
# under WSL, and recent enough (scripts/check-node.sh).
node-check:
	@bash scripts/check-node.sh

# The dependencies of the dashboard, installed again when the lock file
# changes. npm ci empties web/node_modules, then make writes the stamp:
# dependencies installed by another npm, such as the npm of Windows, have
# none, so they are installed again.
WEB_DEPS = web/node_modules/.installed-by-make

$(WEB_DEPS): web/package.json web/package-lock.json | node-check
	cd web && npm ci
	@touch $@

web: $(WEB_DEPS) ## Build the dashboard into web/dist, from the sources and openapi.json (Node.js)
	cd web && npm run gen && npm run build

web-check: web ## Check the types and tests of the dashboard, and that web/dist is committed up to date
	cd web && npm run typecheck && npm test
	@if [ -n "$$(git status --porcelain -- web/dist web/src/schema.d.ts)" ]; then \
		git status --short -- web/dist web/src/schema.d.ts; \
		echo 'web/dist or the API client of the dashboard changed: commit them'; exit 1; \
	fi

web-dev: $(WEB_DEPS) ## Serve the dashboard with live reload on :5173, in front of the API on :8080
	cd web && npm run dev

help: ## Show this help
	@echo 'Usage: make <target>'
	@echo ''
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | sort | awk -F ':.*## ' '{ printf "  %-11s%s\n", $$1, $$2 }'
