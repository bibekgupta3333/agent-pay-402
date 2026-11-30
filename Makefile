# AgentPay root Makefile (D-52). Go targets run inside each module (apps/backend, test);
# infra targets drive infra/compose. Run `make help` for the list.

SHELL := /bin/bash
.DEFAULT_GOAL := help

BACKEND_DIR := apps/backend
TEST_DIR    := test
GO_MODULES  := $(BACKEND_DIR) $(TEST_DIR)
BIN_DIR     := $(CURDIR)/bin
COMMANDS    := agentpayd demo-merchant mockfacilitator

# Pinned by the `tool` directive in apps/backend/go.mod (golangci-lint v2.15.0).
GOLANGCI    := go tool golangci-lint
LINT_CONFIG := $(CURDIR)/$(BACKEND_DIR)/.golangci.yml

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
VERSION_PKG := github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/version
LDFLAGS := -s -w -X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Commit=$(COMMIT)

# Python agent (apps/agent). Its targets are separate from `all` so Go-only machines need no Python.
AGENT_DIR  := apps/agent
AGENT_VENV := $(AGENT_DIR)/.venv
AGENT_PY   := $(CURDIR)/$(AGENT_VENV)/bin/python
PYTHON     ?= python3.12
# Research agent demo (make agent-demo). The API key is read from AGENTPAY_API_KEY in the environment only.
AGENTPAY_BASE_URL ?= http://localhost:18080
TICKER            ?= ETH

COMPOSE := docker compose -f infra/compose/docker-compose.yml
KIND_CLUSTER ?= agentpay
K8S_NAMESPACE ?= agentpay
K8S_ENV_FILE ?= .env.k8s
KIND_IMAGE_TAG ?= dev-$(COMMIT)

# Local dependency endpoints (infra/compose). CI maps its containers to the same host ports, all below
# 32768 so they never collide with the Linux ephemeral range (32768-60999) on GitHub runners.
DATABASE_URL ?= postgres://agentpay:agentpay@localhost:15432/agentpay?sslmode=disable
REDIS_URL    ?= redis://localhost:16379/0
NATS_URL     ?= nats://localhost:14222
INFRA_ENV := DATABASE_URL='$(DATABASE_URL)' REDIS_URL='$(REDIS_URL)' NATS_URL='$(NATS_URL)'
# Dummy dev-only secrets (master key = base64 of 32 zero bytes) so config validation passes locally; never used outside compose (D-48).
DEV_SECRETS_ENV := AGENTPAY_MASTER_KEY='AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=' \
	AGENTPAY_ADMIN_TOKEN='dev-admin-token'

.PHONY: help all fmt fmt-check lint vet test test-integration race build up down migrate audit clean \
	agent-venv agent-fmt agent-lint agent-test agent-demo testnet-smoke kind-up k8s-secrets deploy-kind demo

help: ## List targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

all: fmt-check vet lint test build ## fmt-check, vet, lint, test, build

fmt: ## Format Go code (gofmt + goimports)
	@for m in $(GO_MODULES); do (cd $$m && $(GOLANGCI) fmt --config $(LINT_CONFIG) ./...) || exit 1; done

fmt-check: ## Fail if any Go file needs formatting
	@for m in $(GO_MODULES); do \
		out=$$(cd $$m && $(GOLANGCI) fmt --config $(LINT_CONFIG) --diff ./...) || { echo "$$out"; echo "run 'make fmt'"; exit 1; }; \
		if [ -n "$$out" ]; then echo "$$out"; echo "run 'make fmt'"; exit 1; fi; \
	done

lint: ## Run golangci-lint (incl. the forbidigo time.Now rule, D-32)
	@for m in $(GO_MODULES); do (cd $$m && $(GOLANGCI) run --config $(LINT_CONFIG) ./...) || exit 1; done

vet: ## Run go vet
	@for m in $(GO_MODULES); do (cd $$m && go vet ./...) || exit 1; done

test: ## Run unit tests
	@for m in $(GO_MODULES); do (cd $$m && go test ./...) || exit 1; done

race: ## Run unit tests with the race detector
	@for m in $(GO_MODULES); do (cd $$m && go test -race ./...) || exit 1; done

test-integration: ## Run integration tests with Postgres, Redis and an isolated JetStream
	@set -euo pipefail; \
		if [[ "$(origin NATS_URL)" == file ]]; then \
			broker=$$(docker run -d --rm -p 127.0.0.1::4222 nats:2.15.3-alpine -js -m 8222); \
			trap 'docker stop --timeout 1 "$$broker" >/dev/null' EXIT; \
			for attempt in {1..20}; do \
				docker exec "$$broker" wget -qO /dev/null http://127.0.0.1:8222/healthz && break; sleep 0.25; \
			done; \
			docker exec "$$broker" wget -qO /dev/null http://127.0.0.1:8222/healthz; \
			test_nats="nats://$$(docker port "$$broker" 4222/tcp)"; \
		else test_nats="$(NATS_URL)"; fi; \
		for m in $(GO_MODULES); do \
			(cd "$$m" && $(INFRA_ENV) NATS_URL="$$test_nats" $(DEV_SECRETS_ENV) go test -tags integration -count=1 ./...); \
		done

build: ## Build agentpayd, demo-merchant, mockfacilitator into bin/
	@mkdir -p $(BIN_DIR)
	@for c in $(COMMANDS); do \
		echo "build bin/$$c ($(VERSION), $(COMMIT))"; \
		(cd $(BACKEND_DIR) && go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$$c ./cmd/$$c) || exit 1; \
	done

up: ## Build the app images, start the compose stack and wait until every service is healthy
	VERSION='$(VERSION)' COMMIT='$(COMMIT)' $(COMPOSE) up -d --build --wait --wait-timeout 180

down: ## Stop the compose stack (V=1 also deletes volumes)
	$(COMPOSE) down $(if $(filter 1,$(V)),-v,)

kind-up: ## Create the local kind cluster and load the four sandbox images
	@kind get clusters | grep -Fxq -- "$(KIND_CLUSTER)" || kind create cluster --name "$(KIND_CLUSTER)" --wait 120s
	@set -o pipefail; \
		kubectl --context "kind-$(KIND_CLUSTER)" create namespace "$(K8S_NAMESPACE)" --dry-run=client -o yaml | \
		kubectl --context "kind-$(KIND_CLUSTER)" apply -f -
	@set -e; for binary in $(COMMANDS); do \
		docker build --build-arg CMD="$$binary" --build-arg VERSION="$(VERSION)" --build-arg COMMIT="$(COMMIT)" \
			-t "agentpay-$$binary:$(KIND_IMAGE_TAG)" "$(BACKEND_DIR)"; \
	done
	docker build -t "agentpay-web:$(KIND_IMAGE_TAG)" apps/web
	kind load docker-image --name "$(KIND_CLUSTER)" $(foreach binary,$(COMMANDS) web,agentpay-$(binary):$(KIND_IMAGE_TAG))

deploy-kind: ## Install and test both sandbox Helm releases on the selected kind cluster
	@kind get clusters | grep -Fxq -- "$(KIND_CLUSTER)" || { echo "Run make kind-up first." >&2; exit 1; }
	helm repo add nats https://nats-io.github.io/k8s/helm/charts/
	helm dependency build infra/helm/agentpay-platform
	helm upgrade --install agentpay-platform infra/helm/agentpay-platform \
		-f infra/helm/agentpay-platform/values-kind.yaml --kube-context "kind-$(KIND_CLUSTER)" \
		-n "$(K8S_NAMESPACE)" --wait --timeout 4m
	helm upgrade --install agentpay infra/helm/agentpay \
		-f infra/helm/agentpay/values-kind.yaml --set-string "image.tag=$(KIND_IMAGE_TAG)" \
		--kube-context "kind-$(KIND_CLUSTER)" -n "$(K8S_NAMESPACE)" --wait --timeout 4m
	helm test agentpay --kube-context "kind-$(KIND_CLUSTER)" -n "$(K8S_NAMESPACE)" --timeout 90s

k8s-secrets: ## Create or update the sandbox Secret on the selected local kind cluster
	@bash infra/kind/apply-secrets.sh "$(KIND_CLUSTER)" "$(K8S_NAMESPACE)" "$(K8S_ENV_FILE)"

migrate: ## Apply database migrations (agentpayd migrate)
	cd $(BACKEND_DIR) && $(INFRA_ENV) $(DEV_SECRETS_ENV) go run ./cmd/agentpayd migrate

audit: ## Check ledger, budget and payment invariants INV-1..INV-6
	cd $(BACKEND_DIR) && DATABASE_URL='$(DATABASE_URL)' go run ./cmd/agentpayd audit

demo: ## Run the four demo scenarios against a running DEMO_MODE=true mock API
	@cd $(BACKEND_DIR) && AGENTPAY_BASE_URL='$(AGENTPAY_BASE_URL)' AGENTPAY_ADMIN_TOKEN="$${AGENTPAY_ADMIN_TOKEN:-dev-admin-token}" go run ./cmd/agentpayd demo

agent-venv: $(AGENT_VENV)/.installed ## Create apps/agent/.venv (Python 3.12) with the dev extras

$(AGENT_VENV)/.installed: $(AGENT_DIR)/pyproject.toml
	$(PYTHON) -m venv $(AGENT_VENV)
	$(AGENT_PY) -m pip install -q --upgrade pip
	$(AGENT_PY) -m pip install -q -e '$(AGENT_DIR)[dev]'
	@touch $@

agent-fmt: agent-venv ## Format the Python agent (ruff format + import sort)
	cd $(AGENT_DIR) && $(AGENT_PY) -m ruff check --select I --fix . && $(AGENT_PY) -m ruff format .

agent-lint: agent-venv ## Lint the Python agent (ruff check + ruff format --check)
	cd $(AGENT_DIR) && $(AGENT_PY) -m ruff check . && $(AGENT_PY) -m ruff format --check .

agent-test: agent-venv ## Run the Python agent's unit tests (pytest, no integration)
	cd $(AGENT_DIR) && $(AGENT_PY) -m pytest -m "not integration"

# The sandbox demo reads the agent's persisted spending budget.
agent-demo: agent-venv ## Run the research agent against the local mock stack (AGENTPAY_API_KEY, TICKER=ETH)
	@test -n "$$AGENTPAY_API_KEY" || { echo "set AGENTPAY_API_KEY to an agent key (see docs/demo.md)"; exit 2; }
	$(AGENT_PY) -m agentpay.research_agent --base-url '$(AGENTPAY_BASE_URL)' --ticker '$(TICKER)'

testnet-smoke: agent-venv ## Buy one market-data response on Base Sepolia (requires a funded sandbox agent)
	@test "$$FACILITATOR" = public || { echo "Set FACILITATOR=public to opt in to one testnet purchase"; exit 2; }
	@test "$$($(COMPOSE) exec -T agentpayd printenv FACILITATOR)" = public || { echo "Start the local stack with FACILITATOR=public make up"; exit 2; }
	@AGENTPAY_BASE_URL=http://localhost:18080 $(AGENT_PY) $(AGENT_DIR)/scripts/testnet_smoke.py --public-testnet

clean: ## Remove build output
	rm -rf $(BIN_DIR)
