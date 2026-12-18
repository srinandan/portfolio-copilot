GOOGLE_CLOUD_PROJECT ?= $(shell gcloud config get-value project)
PROJECT_NUMBER ?= $(shell gcloud projects describe ${GOOGLE_CLOUD_PROJECT} --format="value(projectNumber)")
GOOGLE_CLOUD_LOCATION ?= $(shell gcloud config get-value compute/region)
SERVICE_ACCOUNT_EMAIL ?= $(shell echo "portfolio-copilot-frontend-sa@${GOOGLE_CLOUD_PROJECT}.iam.gserviceaccount.com")
_COMMIT_SHA ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo local)

.PHONY: local local-server deploy clean test test-ui test-server build install

install:
	npm ci

# `make local` runs the Vite dev server with hot reload during UI work.
# Vite's dev proxy (vite.config.ts) forwards /api and /health to
# http://localhost:8080 (matching `make local-server`).
local: install
	export _COMMIT_SHA=${_COMMIT_SHA} ;\
	export GOOGLE_CLOUD_PROJECT=${GOOGLE_CLOUD_PROJECT} ;\
	export GOOGLE_CLOUD_PROJECT_NUMBER=${PROJECT_NUMBER} ;\
	export GOOGLE_CLOUD_REGION=${GOOGLE_CLOUD_LOCATION} ;\
	npm run dev

# `make local-server` builds the SPA and runs the Go backend server on port 8080
# (serving both static assets and API routes — the exact production container entrypoint).
local-server: build
	cd .. && STATIC_DIR=frontend/dist PORT=8080 go run ./frontend/server

build: install
	npm run build

test-ui:
	@if [ ! -d node_modules ]; then npm ci; fi
	npm run test -- --coverage

test-server:
	cd .. && go test -race -cover ./frontend/server/...

test: test-ui test-server

DOCUMENT_AI_LOCATION ?= us
DOCUMENT_AI_PROCESSOR_ID ?= $(shell cd .. && go run ./scripts/setup_processor.go -project="$(GOOGLE_CLOUD_PROJECT)" -location="$(DOCUMENT_AI_LOCATION)" 2>/dev/null | tail -n1)
AGENT_SERVICE ?= portfolio-copilot-agent
AGENT_IAP_AUDIENCE ?= $(shell gcloud iam service-accounts describe "$(SERVICE_ACCOUNT_EMAIL)" --project="$(GOOGLE_CLOUD_PROJECT)" --format="value(oauth2ClientId)" 2>/dev/null || true)

# Pass SEC_EDGAR_USER_AGENT strictly through the inherited environment (never
# referenced or expanded by Make or /bin/sh); deploy_frontend.sh validates all
# substitutions before submitting Cloud Build.
deploy: export _COMMIT_SHA := $(_COMMIT_SHA)
deploy: export AGENT_SERVICE := $(AGENT_SERVICE)
deploy: export AGENT_IAP_AUDIENCE := $(AGENT_IAP_AUDIENCE)
deploy: export DOCUMENT_AI_PROCESSOR_ID := $(DOCUMENT_AI_PROCESSOR_ID)
deploy: export DOCUMENT_AI_LOCATION := $(DOCUMENT_AI_LOCATION)
deploy: export GOOGLE_CLOUD_PROJECT := $(GOOGLE_CLOUD_PROJECT)
deploy: export GOOGLE_CLOUD_LOCATION := $(GOOGLE_CLOUD_LOCATION)
deploy:
	../scripts/deploy_frontend.sh

clean:
	rm -rf dist node_modules
