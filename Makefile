SHELL := /bin/bash
GO    ?= go
BIN   := bin/server

.DEFAULT_GOAL := help
.PHONY: help dev up down logs test test-short vet lint vuln build web eval probe tidy env prod tunnel smoke e2e persona

help: ## List targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  %-10s %s\n", $$1, $$2}'

env: ## Create .env from .env.example if missing
	@test -f .env || { cp .env.example .env && echo "created .env from .env.example"; }

dev: env ## Postgres in docker + server on the host (reads .env)
	docker compose up -d --wait postgres
	set -a && source ./.env && set +a && $(GO) run ./cmd/server

up: env ## Build and start the full stack (api + postgres)
	docker compose up -d --build --wait

down: ## Stop the stack (keeps the db volume)
	docker compose down

logs: ## Tail api logs
	docker compose logs -f api

test: ## All tests with the race detector (needs docker for db tests)
	$(GO) test -race ./...

test-short: ## Fast tests: skips database (docker) tests
	$(GO) test -race -short ./...

vet: ## go vet
	$(GO) vet ./...

lint: ## golangci-lint (install: https://golangci-lint.run/welcome/install/)
	@command -v golangci-lint >/dev/null || { echo "golangci-lint not installed"; exit 1; }
	golangci-lint run ./...

vuln: ## govulncheck
	$(GO) run golang.org/x/vuln/cmd/govulncheck@latest ./...

build: ## Static server binary in bin/
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o $(BIN) ./cmd/server

web: ## Build the SPA into web/dist (embedded on next go build)
	@if [ -f web/package.json ]; then cd web && { [ -f package-lock.json ] && npm ci || npm install; } && npm run build; \
	else echo "web/package.json not found: nothing to build"; fi

eval: ## Run the eval harness
	$(GO) run ./cmd/eval

persona: ## Reacting customers and attackers against a running server
	$(GO) run ./cmd/persona

e2e: ## Browser smoke test: server + fake TMS + Postgres + Playwright
	scripts/e2e.sh

probe: ## Re-run the TMS sandbox probes
	$(GO) run ./cmd/probe

tidy: ## go mod tidy
	$(GO) mod tidy

prod: ## Production stack with HTTPS on this VM; run again to update
	sudo --preserve-env=DOMAIN deploy/vm-up.sh

tunnel: ## Temporary public URL for the local stack
	scripts/tunnel.sh

smoke: ## Graders' flow against a deployment: make smoke URL=https://host
	@test -n "$(URL)" || { echo "usage: make smoke URL=https://host"; exit 2; }
	scripts/remote_smoke.sh "$(URL)"
