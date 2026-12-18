# AGENTS.md

Instructions for AI coding agents and human contributors working in this repository.

## Repository Summary

Portfolio Copilot is a personal finance and investment governance reference implementation built on unmodified [`srinandan/agent-harness`](https://github.com/srinandan/agent-harness) on Cloud Run, Agent Registry, Agent Identity Auth Manager, a Go deterministic backend, and a Vue 3 TypeScript web application.

> **Archive branch:** The legacy Python ADK, Agent Runtime, and Managed Agents implementation lives on branch `agent-runtime` (tag `v0.5-agent-runtime-archive`). Do not re-introduce Python orchestrator or Agent Runtime code on `main`.

Read [`docs/spec/00-overview.md`](docs/spec/00-overview.md) and [ADR-0034](docs/adr/0034-agent-harness-cloud-run-and-go-core.md), [ADR-0035](docs/adr/0035-readonly-mcp-and-oauth-3lo-bindings.md), [ADR-0036](docs/adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md), [ADR-0038](docs/adr/0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [ADR-0039](docs/adr/0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md), [ADR-0040](docs/adr/0040-byo-alpaca-paper-keys-and-optional-execution.md), [ADR-0041](docs/adr/0041-agent-harness-v09-structured-outputs.md), [ADR-0042](docs/adr/0042-domain-scoped-mcp-servers-and-bq-obo.md), [ADR-0043](docs/adr/0043-multi-user-standalone-gchat-3lo-obo.md), and [ADR-0044](docs/adr/0044-minimal-custom-iam-roles-and-appid-labeling.md) before making architectural changes.

## Skills Directories

- **`/skills`** holds runtime skills for the deployed Portfolio Copilot agents. They are registered in Agent Registry (`global`) and discovered dynamically at runtime. Changes here trace back to `docs/spec/01-functional.md`.
- **`/.agent/skills`** holds engineering-practice skills for coding agents working in this repository (`concise-code`, `unit-testing`, `code-coverage`, `codebase-design`). Read them before writing code.

## Repository Map

```text
agents/            Declarative Markdown profiles and A2A v1.0 Agent Card templates for unmodified agent-harness
cmd/mcp-server/    Dual-mode read-only Go Cloud Run MCP server binary (advisory + spending)
deploy/            Thin Dockerfiles, Cloud Build configs, and Cloud Run Knative service templates
docs/{spec,adr}/   Spec-driven design and ADRs (read 0034-0036 for current architecture)
skills/            8 runtime skills registered in Agent Registry (global)
pkg/               Go core libraries: contracts, finance, market, alpaca, mcpserver, store, bigquery, documentai
frontend/          Vue 3 TypeScript SPA and Go BFF server (A2A v1.0 client, fail-closed Reviewer and HITL gate)
scripts/           Bash, gcloud, Go, and Python scripts for provisioning, deployment, and test data
install/           End-to-end installation and setup guide
.agent/skills/     Engineering-practice skills for coding agents
```

## Platform Boundary Rule

Do **not** copy or fork `agent-harness` Go code into this repository. Follow the three-tier ladder:

1. Configure behavior through declarative `agents/*.md`, `skills/*/SKILL.md`, `pkg/mcpserver/`, and Cloud Run environment variables.
2. Upstream generic runtime gaps or `docs/forking.md` improvements to `srinandan/agent-harness` and bump `HARNESS_TAG`.
3. Add fork-local code only as a last resort.

## Build and Test

```bash
# Full verification (schema sync, go vet, all Go, Vue, and Python script tests)
DOCUMENT_AI_PROCESSOR_ID=none make check

# Linting only (schema sync and go vet) - must pass before pushing
DOCUMENT_AI_PROCESSOR_ID=none make lint

# Go packages and binaries
go build ./...
go test -race ./pkg/... ./cmd/... ./frontend/server/... -cover

# Frontend UI (Vue and TypeScript)
cd frontend && npm run build && npm run test -- --coverage

# Python helper scripts (stdlib unittest)
python3 -m unittest discover -s scripts -p 'test_*.py' -v
```

## Branching and PR Workflow

- Do not commit or push directly to `main`. Route all changes through a feature or fix branch and a Pull Request.
- For large changes or architectural features, create a GitHub issue outlining scope, rationale, and design decisions, then link Pull Requests to it.
- For smaller changes or bug fixes, create a feature branch and open a Pull Request.

## Pre-Push Checklist

Run local verification before pushing a branch or opening a PR:

```bash
DOCUMENT_AI_PROCESSOR_ID=none make check
go build ./...
cd frontend && npm run build
```

## Deployment

Use root `Makefile` targets rather than ad-hoc `gcloud` commands:

```bash
# Deploy full stack (advisory & spending MCP servers, copilot agent, reviewer agent, frontend)
make deploy

# Individual services
make deploy-mcp
make deploy-advisory-mcp
make deploy-spending-mcp
make deploy-copilot-agent
make deploy-reviewer-agent
make deploy-gchat
make configure-gchat
make deploy-frontend

# Agent Registry, IAM, IAP, and Auth Manager bindings
make register-mcp
make register-advisory-mcp
make register-spending-mcp
make register-skills
make bind-copilot-agent
make bind-reviewer-agent

# Environment provisioning and test fixtures
make setup-all
make load-testdata
```

## Security and Hygiene

- Use conventional commits (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`).
- Do not hardcode personal GCP project IDs, project numbers, or environment-specific Cloud Run URLs in Dockerfiles, Cloud Build configs, scripts, docs, or PR descriptions. Parameterize via `${PROJECT_ID}`, build args, or environment variables.
- Do not commit secrets, tokens, or credentials; use Secret Manager or `0600` temporary `--flags-file` inputs.
- Ensure each skill in `/skills` has valid YAML frontmatter, no `TODO` markers, and a valid `manifest.json` (`id` field) before registering in Agent Registry.
- Use the single `appid=portfolio-copilot` label (plus `component` on Cloud Run services) on label-capable GCP resources; do not add a legacy `app` label ([ADR-0044](docs/adr/0044-minimal-custom-iam-roles-and-appid-labeling.md)).
- Keep all portfolio, HITL, and audit-log writes (Firestore `(default)` database) and brokerage calls (Alpaca paper trading) inside the trusted Go BFF (`frontend/server/`). Both agent services and `portfolio-copilot-advisory-mcp` remain read-only against `(default)`; `portfolio-copilot-agent` may persist ephemeral sandbox workspace files only in a dedicated named Firestore database (`agent-workspaces`) isolated via a database-scoped IAM Condition.
