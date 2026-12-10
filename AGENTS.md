# AGENTS.md

Instructions for any AI coding agent (Claude Code, Antigravity, Jetski, or similar)
working in this repository. Human contributors should read this too.

## What this repo is

Portfolio Copilot is a personal finance and investment governance reference
implementation built on unmodified [`srinandan/agent-harness`](https://github.com/srinandan/agent-harness)
on Cloud Run, Agent Registry, Agent Identity Auth Manager, and an all-Go
deterministic backend with a Vue 3 TypeScript SPA.

> **Archive branch:** The legacy Python ADK / Vertex AI Agent Runtime / Managed
> Agents implementation is permanently archived on branch `agent-runtime`
> (tag `v0.5-agent-runtime-archive`). Do not re-introduce Python orchestrator
> or Agent Runtime code on `main`.

Start with [`docs/spec/00-overview.md`](docs/spec/00-overview.md) and
[ADR-0034](docs/adr/0034-agent-harness-cloud-run-and-go-core.md),
[ADR-0035](docs/adr/0035-readonly-mcp-and-oauth-3lo-bindings.md), and
[ADR-0036](docs/adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md)
before making architectural changes.

## Two different "skills" folders

- **`/skills`** holds runtime skills for the deployed Portfolio Copilot agents.
  They are registered in Agent Registry (`global`) and discovered dynamically at
  runtime. Any change here should trace back to `docs/spec/01-functional.md`.
- **`/.agent/skills`** holds engineering-practice skills for you, the coding
  agent working on this repo (`concise-code`, `unit-testing`, `code-coverage`,
  `codebase-design`). Read them before writing code.

## Repo map

```
agents/            Declarative Markdown profiles (copilot.md, reviewer.md) for unmodified agent-harness
cmd/mcp-server/    Read-only Go Cloud Run MCP server binary (portfolio-copilot-mcp)
deploy/            Thin Dockerfiles, Cloud Build configs, and Cloud Run Knative service templates
docs/{spec,adr}/   Spec-driven design and ADRs (read 0034-0036 for current architecture)
skills/            8 runtime skills registered in Agent Registry (global)
pkg/               Go core libraries: contracts, finance, market, alpaca, mcpserver, store, bigquery, documentai
frontend/          Vue 3 TypeScript SPA + Go BFF server (A2A v1.0 client, fail-closed Reviewer & HITL gate)
scripts/           Bash/gcloud/Go/Python scripts for infra provisioning, deployment, and test data
install/           End-to-end installation and setup guide
.agent/skills/     Engineering-practice skills for coding agents
```

## Platform Boundary Rule

Do **not** copy or fork `agent-harness` Go code into this repository. Follow the
three-tier ladder:
1. Configure behavior through declarative `agents/*.md`, `skills/*/SKILL.md`,
   `pkg/mcpserver/`, and Cloud Run env vars.
2. Upstream generic runtime gaps or `docs/forking.md` improvements to
   `srinandan/agent-harness` and bump `HARNESS_TAG`.
3. Only add fork-local code as a last resort.

## Build & test

```bash
# Full verification (schema sync + go vet + all Go tests + all Vue tests)
DOCUMENT_AI_PROCESSOR_ID=none make check

# Linting only (schema sync + go vet) — MUST pass before pushing any code
DOCUMENT_AI_PROCESSOR_ID=none make lint

# Go packages and binaries
go build ./...
go test ./pkg/... ./cmd/... ./frontend/server/... -cover

# Frontend UI (Vue + TS)
cd frontend && npm run build && npm run test -- --coverage
```

## Branching & PR Workflow (Mandatory)

- **Never commit or push directly to `main`.** All changes must go through a feature/fix branch and a Pull Request.
- **For large changes / architectural features:** Create a GitHub issue first outlining scope, rationale, and design decisions, then link Pull Requests to it.
- **For smaller changes / bug fixes:** Create a feature branch and open a Pull Request.

## Pre-Push Checklist (Mandatory)

Never push a branch or open/update a PR until local checks pass:
```bash
DOCUMENT_AI_PROCESSOR_ID=none make check
cd frontend && npm run build
```

## Deployment — Always Use Makefile

Always use the root `Makefile` targets rather than ad-hoc `gcloud` commands:

```bash
# Deploy full stack (MCP server + copilot agent + reviewer agent + frontend)
make deploy

# Individual services
make deploy-mcp
make deploy-copilot-agent
make deploy-reviewer-agent
make deploy-frontend

# Agent Registry & IAM / IAP / Auth Manager bindings
make register-mcp
make register-skills
make bind-copilot-agent
make bind-reviewer-agent

# Environment provisioning & test fixtures
make setup-all
make load-testdata
```

## Security & Hygiene Conventions

- Conventional commits (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`)
- **Never hardcode personal GCP project IDs, project numbers, or environment-specific Cloud Run URLs** in Dockerfiles, Cloud Build configs, scripts, docs, or PR descriptions. Always parameterize via `${PROJECT_ID}`, build args, or env vars.
- **No secrets, tokens, or credentials committed anywhere**; use Secret Manager or `0600` temp `--flags-file` inputs.
- Every skill in `/skills` must have valid YAML frontmatter, no `TODO`s, and a valid `manifest.json` (`id` field) before registering in Agent Registry.
- Keep all writes (Firestore mutations, audit logs) and brokerage calls (Alpaca paper trading) strictly inside the trusted Go BFF (`frontend/server/`). Both agent services and `portfolio-copilot-mcp` must remain strictly read-only.
