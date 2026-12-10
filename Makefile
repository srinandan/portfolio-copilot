GOOGLE_CLOUD_PROJECT ?= $(shell gcloud config get-value project 2>/dev/null)
GOOGLE_CLOUD_LOCATION ?= $(shell gcloud config get-value compute/region 2>/dev/null)
ifeq ($(GOOGLE_CLOUD_LOCATION),)
  GOOGLE_CLOUD_LOCATION := us-central1
endif
AGENT_REGISTRY_LOCATION ?= global
DOCUMENT_AI_LOCATION ?= us
DOCUMENT_AI_PROCESSOR_ID ?= $(shell go run ./scripts/setup_processor.go -project="$(GOOGLE_CLOUD_PROJECT)" -location="$(DOCUMENT_AI_LOCATION)" 2>/dev/null | tail -n1)
_COMMIT_SHA ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo local)

# Propagate these to the delegated per-service Makefiles (orchestrator/, frontend/)
# so `make deploy` reuses the values computed here — including the us-central1
# fallback and _COMMIT_SHA — instead of each sub-make recomputing them. Without
# this a delegated deploy with no gcloud compute/region configured would get an
# empty --region.
export GOOGLE_CLOUD_PROJECT GOOGLE_CLOUD_LOCATION AGENT_REGISTRY_LOCATION DOCUMENT_AI_LOCATION DOCUMENT_AI_PROCESSOR_ID _COMMIT_SHA

.PHONY: help install deploy deploy-orchestrator deploy-frontend deploy-mcp deploy-copilot-agent bind-copilot-agent deploy-managed-agent register-skills register-mcp setup-mcp-sa setup-agent-engine setup-model-armor setup-all load-testdata local-orchestrator local-frontend local-server local-ui local-mcp test test-orchestrator test-go test-frontend lint check clean

help:
	@echo "Portfolio Copilot Makefile"
	@echo "--------------------------"
	@echo "Local Development:"
	@echo "  make install                  - Install all Python and frontend dependencies"
	@echo "  make local-orchestrator       - Run Python ADK orchestrator locally on :8000"
	@echo "  make local-frontend           - Run Vue Vite dev server with hot reload on :5173"
	@echo "  make local-server             - Build SPA & run Go backend server on :8080"
	@echo "  make local-mcp                - Run read-only Go MCP server locally on :8081"
	@echo ""
	@echo "Testing & Linting:"
	@echo "  make test                     - Run test suites across Python, Go, and Vue"
	@echo "  make lint                     - Run linters across Python and Go (ruff + go vet)"
	@echo "  make check                    - Run all linters and all test suites before push"
	@echo ""
	@echo "Cloud Deployment:"
	@echo "  make deploy                   - Deploy full stack (orchestrator + frontend)"
	@echo "  make deploy-orchestrator      - Deploy orchestrator container to Vertex AI Agent Runtime"
	@echo "  make deploy-frontend          - Deploy frontend & Go server to Cloud Run"
	@echo "  make deploy-mcp               - Deploy read-only Go MCP server to Cloud Run"
	@echo "  make deploy-copilot-agent     - Deploy portfolio-copilot-agent on Cloud Run (agent-harness)"
	@echo "  make bind-copilot-agent       - Configure IAM, IAP, and Agent Registry bindings for copilot agent"
	@echo "  make register-mcp             - Register Cloud Run MCP server & tool spec in Agent Registry"
	@echo "  make setup-mcp-sa             - Create dedicated read-only service account for MCP server"
	@echo "  make deploy-managed-agent     - Provision worker Managed Agent in Vertex AI"
	@echo "  make register-skills          - Register all runtime skills in Agent Registry"
	@echo ""
	@echo "Infra Provisioning & Test Data:"
	@echo "  make setup-agent-engine       - Setup Agent Runtime IAM, APIs, and permissions"
	@echo "  make setup-model-armor        - Configure Google Cloud Model Armor floor settings"
	@echo "  make setup-all                - End-to-end infra & services setup (setup_all.sh)"
	@echo "  make load-testdata            - Seed BigQuery and Firestore with canonical test data"
	@echo ""
	@echo "Teardown:"
	@echo "  make clean                    - DELETE the deployed orchestrator Agent Engine(s) in GCP"

install:
	cd frontend && npm ci
	cd orchestrator && uv sync

local-orchestrator:
	PORT=8000 $(MAKE) -C orchestrator local

local-frontend:
	$(MAKE) -C frontend local

local-ui: local-frontend

local-server:
	$(MAKE) -C frontend local-server

local-mcp:
	PORT=8081 go run ./cmd/mcp-server

setup-mcp-sa:
	./scripts/setup_mcp_sa.sh "$(GOOGLE_CLOUD_PROJECT)"

deploy-mcp:
	./scripts/deploy_mcp.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

deploy-copilot-agent:
	./scripts/deploy_copilot_agent.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

bind-copilot-agent:
	./scripts/setup_copilot_bindings.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

register-mcp:
	./scripts/register_mcp.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

deploy-orchestrator:
	$(MAKE) -C orchestrator deploy

deploy-frontend:
	$(MAKE) -C frontend deploy

deploy: deploy-orchestrator deploy-frontend

deploy-managed-agent:
	./scripts/setup_managed_agent.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

register-skills:
	./scripts/register_all_skills.sh "$(GOOGLE_CLOUD_PROJECT)" "$(AGENT_REGISTRY_LOCATION)"

setup-agent-engine:
	./scripts/setup_agent_engine.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

setup-documentai:
	./scripts/setup_documentai.sh "$(GOOGLE_CLOUD_PROJECT)" "$(DOCUMENT_AI_LOCATION)"

setup-model-armor:
	./scripts/setup_model_armor.sh "$(GOOGLE_CLOUD_PROJECT)"

setup-all:
	./scripts/setup_all.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

load-testdata:
	./scripts/load_test_data.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

test-orchestrator:
	$(MAKE) -C orchestrator test

# frontend/server's Go tests run under `test-frontend`; scope this to the shared
# Go libraries (pkg/...) so `make test` doesn't compile and run frontend/server twice.
test-go:
	go test ./pkg/... -cover

test-frontend:
	$(MAKE) -C frontend test

test: test-orchestrator test-go test-frontend

lint:
	uv run --project orchestrator ruff check .
	go vet ./...

check: lint test

clean:
	$(MAKE) -C orchestrator clean
