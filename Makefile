GOOGLE_CLOUD_PROJECT ?= $(shell gcloud config get-value project 2>/dev/null)
GOOGLE_CLOUD_LOCATION ?= $(shell gcloud config get-value compute/region 2>/dev/null)
ifeq ($(GOOGLE_CLOUD_LOCATION),)
  GOOGLE_CLOUD_LOCATION := us-central1
endif
AGENT_REGISTRY_LOCATION ?= global
DOCUMENT_AI_LOCATION ?= us
DOCUMENT_AI_PROCESSOR_ID ?= $(shell go run ./scripts/setup_processor.go -project="$(GOOGLE_CLOUD_PROJECT)" -location="$(DOCUMENT_AI_LOCATION)" 2>/dev/null | tail -n1)
_COMMIT_SHA ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo local)

export GOOGLE_CLOUD_PROJECT GOOGLE_CLOUD_LOCATION AGENT_REGISTRY_LOCATION DOCUMENT_AI_LOCATION DOCUMENT_AI_PROCESSOR_ID _COMMIT_SHA

.PHONY: help install deploy deploy-frontend deploy-mcp deploy-advisory-mcp deploy-spending-mcp deploy-copilot-agent bind-copilot-agent deploy-reviewer-agent bind-reviewer-agent deploy-gchat configure-gchat register-skills register-mcp register-advisory-mcp register-spending-mcp setup-mcp-sa setup-kms setup-documentai setup-model-armor setup-all audit-labels ensure-labels load-testdata local-frontend local-server local-ui local-mcp test test-go test-frontend test-scripts lint license-check license-fix check

help:
	@echo "Portfolio Copilot Makefile"
	@echo "--------------------------"
	@echo "Local Development:"
	@echo "  make install                  - Install frontend Node dependencies"
	@echo "  make local-frontend           - Run Vue Vite dev server with hot reload on :5173"
	@echo "  make local-server             - Build SPA & run Go backend server on :8080"
	@echo "  make local-mcp                - Run read-only Go MCP server locally on :8081"
	@echo ""
	@echo "Testing & Linting:"
	@echo "  make test                     - Run test suites across Go (cmd, pkg, frontend/server), Vue, and Python scripts"
	@echo "  make lint                     - Run schema-sync, gofmt check, go vet, and golangci-lint (if installed)"
	@echo "  make license-check            - Check Apache 2.0 license headers via addlicense"
	@echo "  make license-fix              - Add missing Apache 2.0 license headers via addlicense"
	@echo "  make check                    - Run all linters and all test suites before push"
	@echo ""
	@echo "Cloud Deployment:"
	@echo "  make deploy                   - Deploy full stack (MCP servers + copilot agent + reviewer agent + frontend)"
	@echo "  make deploy-mcp               - Deploy both advisory and spending Go MCP servers to Cloud Run"
	@echo "  make deploy-advisory-mcp      - Deploy advisory Go MCP server to Cloud Run"
	@echo "  make deploy-spending-mcp      - Deploy spending Go MCP server (BigQuery 3LO OBO) to Cloud Run"
	@echo "  make deploy-copilot-agent     - Deploy portfolio-copilot-agent on Cloud Run (agent-harness)"
	@echo "  make deploy-reviewer-agent    - Deploy independent portfolio-copilot-reviewer-agent on Cloud Run"
	@echo "  make deploy-gchat             - Deploy optional portfolio-copilot-gchat Google Chat adapter"
	@echo "  make configure-gchat          - Configure Google Workspace Add-on Chat app via gcloud"
	@echo "  make deploy-frontend          - Deploy frontend & Go BFF server to Cloud Run"
	@echo "  make bind-copilot-agent       - Configure IAM, IAP, and Agent Registry bindings for copilot agent"
	@echo "  make bind-reviewer-agent      - Configure IAM and IAP access for reviewer agent"
	@echo "  make register-mcp             - Register both advisory and spending MCP servers & tool specs in Agent Registry"
	@echo "  make register-advisory-mcp    - Register advisory MCP server & tool spec in Agent Registry"
	@echo "  make register-spending-mcp    - Register spending MCP server & tool spec in Agent Registry"
	@echo "  make register-skills          - Register all runtime skills in Agent Registry"
	@echo "  make setup-mcp-sa             - Create dedicated read-only service accounts and custom IAM roles for MCP servers"
	@echo ""
	@echo "Infra Provisioning & Test Data:"
	@echo "  make setup-kms                - Provision Cloud KMS key for optional per-user Alpaca credentials"
	@echo "  make setup-documentai         - Provision Document AI W-2 parser processor"
	@echo "  make setup-model-armor        - Configure Google Cloud Model Armor floor settings & templates"
	@echo "  make setup-all                - End-to-end infra & services setup (setup_all.sh)"
	@echo "  make audit-labels             - Audit appid label across label-capable GCP resources"
	@echo "  make ensure-labels            - Idempotently enforce appid label (removing legacy app) across GCP resources"
	@echo "  make load-testdata            - Seed BigQuery and Firestore with canonical test data"

install:
	cd frontend && npm ci

local-frontend:
	$(MAKE) -C frontend local

local-ui: local-frontend

local-server:
	$(MAKE) -C frontend local-server

local-mcp:
	PORT=8081 go run ./cmd/mcp-server

setup-mcp-sa:
	./scripts/setup_mcp_sa.sh "$(GOOGLE_CLOUD_PROJECT)"

deploy-advisory-mcp:
	./scripts/deploy_mcp.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)" advisory

deploy-spending-mcp:
	./scripts/deploy_mcp.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)" spending

deploy-mcp: deploy-advisory-mcp deploy-spending-mcp

deploy-copilot-agent:
	./scripts/deploy_copilot_agent.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

bind-copilot-agent:
	./scripts/setup_copilot_bindings.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

deploy-reviewer-agent:
	./scripts/deploy_reviewer_agent.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

bind-reviewer-agent:
	./scripts/setup_reviewer_bindings.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

deploy-gchat:
	./scripts/deploy_gchat.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

configure-gchat:
	./scripts/configure_gchat_app.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

register-advisory-mcp:
	./scripts/register_mcp.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)" portfolio-copilot-advisory-mcp advisory

register-spending-mcp:
	./scripts/register_mcp.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)" portfolio-copilot-spending-mcp spending

register-mcp: register-advisory-mcp register-spending-mcp

deploy-frontend:
	$(MAKE) -C frontend deploy

deploy: deploy-mcp deploy-copilot-agent deploy-reviewer-agent deploy-frontend

register-skills:
	./scripts/register_all_skills.sh "$(GOOGLE_CLOUD_PROJECT)" "$(AGENT_REGISTRY_LOCATION)"

setup-kms:
	./scripts/setup_kms.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

setup-documentai:
	./scripts/setup_documentai.sh "$(GOOGLE_CLOUD_PROJECT)" "$(DOCUMENT_AI_LOCATION)"

setup-model-armor:
	./scripts/setup_model_armor.sh "$(GOOGLE_CLOUD_PROJECT)"

setup-all:
	./scripts/setup_all.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

audit-labels:
	./scripts/ensure_labels.sh --check "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

ensure-labels:
	./scripts/ensure_labels.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

load-testdata:
	./scripts/load_test_data.sh "$(GOOGLE_CLOUD_PROJECT)" "$(GOOGLE_CLOUD_LOCATION)"

test-go:
	go test -race -cover ./pkg/... ./cmd/... ./frontend/server/...

test-frontend:
	$(MAKE) -C frontend test-ui

test-scripts:
	python3 -m unittest discover -s scripts -p 'test_*.py' -v

test: test-go test-frontend test-scripts

lint:
	./scripts/sync-schemas.sh --check
	@go_files=$$(find pkg cmd frontend/server scripts -name '*.go' 2>/dev/null); \
	if [ -n "$$go_files" ]; then \
		unformatted=$$(gofmt -l $$go_files); \
		if [ -n "$$unformatted" ]; then \
			echo "Unformatted Go files:"; echo "$$unformatted"; exit 1; \
		fi; \
	fi
	go vet ./...
	@if [ "$${SKIP_GOLANGCI_LINT:-0}" != "1" ]; then \
		if command -v golangci-lint >/dev/null 2>&1; then \
			golangci-lint run ./...; \
		else \
			echo "golangci-lint not found in PATH; skipping (CI runs golangci-lint v2.16.0)."; \
		fi; \
	fi
	@if [ "$${SKIP_ADDLICENSE:-0}" != "1" ]; then \
		if command -v addlicense >/dev/null 2>&1; then \
			$(MAKE) --no-print-directory license-check; \
		else \
			echo "addlicense not found in PATH; skipping (CI runs addlicense v1.2.0)."; \
		fi; \
	fi

ADDLICENSE_IGNORES := -ignore "frontend/node_modules/**" -ignore "frontend/dist/**" -ignore "frontend/coverage/**" -ignore ".git/**"

license-check:
	addlicense -check $(ADDLICENSE_IGNORES) .

license-fix:
	addlicense -c "Google LLC" -l apache -y 2026 $(ADDLICENSE_IGNORES) .

check: lint test
