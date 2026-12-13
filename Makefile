SHELL := /bin/bash
API_DIR := services/api
COMPOSE := docker compose

.PHONY: help env up down logs ps rebuild test test-verbose test-integration vet fmt lint build migrate seed demo smoke dashboard-dev dashboard-check tf-fmt tf-lint tf-validate clean

help: ## show targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "%-18s %s\n", $$1, $$2}'

env: ## create .env from .env.example if missing
	@test -f .env || (cp .env.example .env && echo "created .env — replace JWT_SECRET and BOOTSTRAP_TOKEN before sharing")

up: env ## start the full local stack
	$(COMPOSE) up -d --build
	@echo "API      http://localhost:8080/healthz"
	@echo "Dashboard http://localhost:3000"
	@echo "Grafana  http://localhost:3001 (admin/admin)"
	@echo "Prometheus http://localhost:9090"

down: ## stop the stack
	$(COMPOSE) down

logs: ## tail api + worker logs
	$(COMPOSE) logs -f api worker

ps: ## show service status
	$(COMPOSE) ps

rebuild: ## rebuild images from scratch
	$(COMPOSE) build --no-cache

test: ## go test -race ./...
	cd $(API_DIR) && go test -race ./...

test-verbose: ## go test -v -race ./...
	cd $(API_DIR) && go test -v -race ./...

test-integration: ## real Postgres/PostGIS + Redis tests (datastores must be up)
	cd $(API_DIR) && TEST_DATABASE_URL="$${TEST_DATABASE_URL:-postgres://waypoint:waypoint-dev-password@localhost:$${POSTGRES_PORT:-5432}/waypoint?sslmode=disable}" \
		TEST_REDIS_ADDR="$${TEST_REDIS_ADDR:-localhost:$${REDIS_PORT:-6379}}" \
		go test -tags=integration -race -v ./internal/store/postgres

vet: ## go vet ./...
	cd $(API_DIR) && go vet ./...

fmt: ## gofmt + terraform fmt
	cd $(API_DIR) && gofmt -w .
	terraform -chdir=infra/terraform fmt -recursive || true

lint: ## golangci-lint (if installed) + vet
	cd $(API_DIR) && go vet ./...
	@if command -v golangci-lint >/dev/null; then cd $(API_DIR) && golangci-lint run; else echo "golangci-lint not installed; vet passed"; fi

build: ## build all Go binaries
	cd $(API_DIR) && go build ./...

migrate: ## run migrations in a one-off container
	$(COMPOSE) run --rm migrate

seed: ## provision a demo tenant and print credentials
	$(COMPOSE) run --rm --entrypoint /app/seed api

demo: ## provision a rich demo tenant and print API keys
	./scripts/demo-data.sh

smoke: ## end-to-end curl smoke test against a running stack
	./scripts/smoke.sh

dashboard-dev: ## run the dashboard against localhost:8080
	cd apps/dashboard && npm install && npm run dev

dashboard-check: ## lint, typecheck and build the dashboard
	cd apps/dashboard && npm run lint && npx tsc --noEmit && npm run build

tf-fmt: ## terraform fmt via docker (no local install needed)
	docker run --rm -v "$(PWD)/infra/terraform:/tf" -w /tf hashicorp/terraform:1.9 fmt -recursive

tf-lint: ## tflint via docker (pinned ruleset)
	docker run --rm --entrypoint /bin/sh -v "$(PWD)/infra/terraform:/tf" -w /tf \
		ghcr.io/terraform-linters/tflint:v0.53.0 -c "tflint --init && tflint --recursive"

tf-validate: ## terraform init + validate via docker
	docker run --rm -v "$(PWD)/infra/terraform:/tf" -w /tf hashicorp/terraform:1.9 init -backend=false
	docker run --rm -v "$(PWD)/infra/terraform:/tf" -w /tf hashicorp/terraform:1.9 validate

clean: ## stop stack and remove volumes (destroys local data)
	$(COMPOSE) down -v
