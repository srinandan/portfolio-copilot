# Portfolio Copilot

[![CI](https://github.com/srinandan/portfolio-copilot/actions/workflows/ci.yml/badge.svg)](https://github.com/srinandan/portfolio-copilot/actions/workflows/ci.yml)
[![OSV-Scanner](https://github.com/srinandan/portfolio-copilot/actions/workflows/osv-scanner.yml/badge.svg)](https://github.com/srinandan/portfolio-copilot/actions/workflows/osv-scanner.yml)
[![CodeQL](https://github.com/srinandan/portfolio-copilot/actions/workflows/codeql.yml/badge.svg)](https://github.com/srinandan/portfolio-copilot/actions/workflows/codeql.yml)
[![Release](https://img.shields.io/github/v/tag/srinandan/portfolio-copilot?label=version)](https://github.com/srinandan/portfolio-copilot/tags)
[![License](https://img.shields.io/github/license/srinandan/portfolio-copilot)](./LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/srinandan/portfolio-copilot?filename=go.mod)](./go.mod)
[![Node Version](https://img.shields.io/badge/node-24+-green.svg)](./frontend/package.json)

Portfolio Copilot is a personal finance and investment governance reference implementation built on Google Cloud's **Agent Harness** ([`srinandan/agent-harness`](https://github.com/srinandan/agent-harness)) on Cloud Run, **Agent Registry**, **Agent Identity Auth Manager**, and an all-Go deterministic backend with a Vue 3 TypeScript web UI.

Given a user goal, `portfolio-copilot-agent` dynamically discovers authorized skills from Agent Registry, calls a dedicated read-only Go MCP server and BigQuery OneMCP for authoritative numbers, and hands drafted trade proposals to the trusted Go BFF. Before a human approves any paper trade, an independent Cloud Run Critic service (`portfolio-reviewer-agent`) and a fail-closed Go compliance floor audit the action against the user's Investment Policy Statement (IPS).

> **Archive note:** The legacy Python ADK / Vertex AI Agent Runtime / Managed Agents implementation is permanently archived on branch [`agent-runtime`](https://github.com/srinandan/portfolio-copilot/tree/agent-runtime) (tag `v0.5-agent-runtime-archive`).
>
> **Disclaimer:** This repository is an educational reference implementation. It does not provide financial advice, and all trade execution is wired strictly to Alpaca's paper trading sandbox.

---

## Key Capabilities

- **Zero-Fork Agent Harness Consumption:** Both Cloud Run agent services (`portfolio-copilot-agent` and `portfolio-reviewer-agent`) layer declarative Markdown profiles (`agents/*.md`) directly on unmodified `agent-harness-brain-base:v0.8.2` + `agent-harness-hands:v0.8.2` (zero copied harness Go code). See [ADR-0034](docs/adr/0034-agent-harness-cloud-run-and-go-core.md).
- **Dynamic Skill Discovery & Hot Revocation:** All 8 runtime skills live in Agent Registry (`global`). Adding, updating, or revoking a skill takes effect on the next turn with zero container redeploys.
- **Dedicated Read-Only Go Cloud Run MCP (`portfolio-copilot-mcp`):** Exposes 7 deterministic read-only financial math and portfolio inspection tools (`pkg/finance`, `pkg/market`) under a dedicated `portfolio-copilot-mcp-sa` (`roles/datastore.viewer` only, zero write permissions, zero brokerage secrets). See [ADR-0035](docs/adr/0035-readonly-mcp-and-oauth-3lo-bindings.md).
- **OAuth 2.0 3LO Auth Manager + Agent Registry Bindings:** `portfolio-copilot-agent` discovers both `portfolio-copilot-mcp` and Google Cloud BigQuery OneMCP (`https://bigquery.googleapis.com/mcp`) through Agent Registry Bindings backed by a PKCE S256 Auth Manager 3LO provider (`X-Serverless-Authorization` for Cloud Run IAM + forwarded `Authorization` OBO user token).
- **Independent Two-Agent Segregation of Duties & Go HITL Gate:** Drafted trades are audited by an independent read-only Cloud Run A2A Reviewer service (`portfolio-reviewer-agent`) plus a fail-closed Go IPS rule engine (`pkg/finance.CheckAllRules`). Only the trusted Go BFF (`portfolio-copilot-frontend`) holds Alpaca paper secrets and Firestore write permissions, executing trades strictly after human approval. See [ADR-0036](docs/adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md).
- **Document & Data Ingestion:** Streams bank transaction CSVs into BigQuery with deduplication, persists versioned IPS and snapshots in Firestore, and parses IRS Form W-2 PDFs via Google Cloud Document AI (automatic SSN masking). See [ADR-0026](docs/adr/0026-w2-document-ai-ingestion-and-profile-sync.md).
- **Advisory Equity Research:** Synchronous DCF valuation from SEC EDGAR fundamentals (`pkg/market`) and IPS suitability scoring (`pkg/finance`). Advisory only. See [ADR-0028](docs/adr/0028-equity-research-and-suitability-advisory-analysis.md).

---

## System Architecture

```text
 ┌────────────────────────────────────────────────────────────────────────────────────────┐
 │                              Vue 3 + TypeScript SPA                                    │
 │         (Dashboard, Portfolio & Equity Analyzer, Spending, Profile & W-2 Hub)          │
 └───────────────────────────────────────────┬────────────────────────────────────────────┘
                                             │ HTTP / JSON & SSE Stream
 ┌───────────────────────────────────────────▼────────────────────────────────────────────┐
 │                   portfolio-copilot-frontend (Go BFF on Cloud Run)                     │
 │  • Static SPA host, Firestore CRUD/Audit writes, BigQuery CSV upload, Document AI W-2  │
 │  • Synchronous /api/onboarding & /api/analysis/equity (pkg/finance, pkg/market)        │
 │  • A2A v1.0 streaming client (Native Cloud Run IAP) + Fail-Closed Go HITL & Alpaca Gate│
 └───────┬──────────────────────────┬──────────────────────────┬──────────────────────────┘
         │                          │ A2A v1.0 (IAP)           │ A2A v1.0 (IAP)
         │ Firestore R/W,           ▼                          ▼
         │ BQ Insert,   ┌───────────────────────┐  ┌──────────────────────────┐
         │ DocAI,       │portfolio-copilot-agent│  │ portfolio-reviewer-agent │
         │ Alpaca Paper │ (agent-harness v0.8.2)│  │  (agent-harness v0.8.2)  │
         │              │ • agents/copilot.md   │  │ • agents/reviewer.md     │
         │              │ • Cloud Run Sandbox   │  │ • Strictly read-only     │
         │              │ • Model Armor + GEAP  │  │ • Model Armor + GEAP     │
         │              └───┬───────────┬───────┘  └────────────┬─────────────┘
         │                  │           │                       │
         │   Agent Registry │   Bindings│ (3LO OBO +            │ Direct Cloud Run IAM
         │   Skills (global)│   X-Serverless-Auth)              │ (X-Serverless-Auth)
         │                  │           ├───────────────────────┤
         │                  │           ▼                       ▼
         │                  │  ┌──────────────────────┐ ┌─────────────────────┐
         │                  │  │portfolio-copilot-mcp │ │  BigQuery OneMCP    │
         │                  │  │(Go Cloud Run MCP, RO)│ │bigquery.googleapis  │
         │                  │  │• portfolio-copilot-  │ │.com/mcp (3LO OBO)   │
         │                  │  │  mcp-sa (viewer only)│ └─────────────────────┘
         │                  │  └──────────┬───────────┘
         ▼                  ▼             ▼
 ┌────────────────────────────────────────────────────────────────────────────────────────┐
 │  Google Cloud Data & Governance: Firestore, BigQuery, Document AI, Agent Registry,     │
 │  Agent Identity Auth Manager (3LO PKCE), Model Armor, GEAP Sessions, Cloud Trace       │
 └────────────────────────────────────────────────────────────────────────────────────────┘
```

For architectural decisions and contracts, see [Architecture Decision Records (ADRs)](docs/adr/) (especially [ADR-0034](docs/adr/0034-agent-harness-cloud-run-and-go-core.md), [ADR-0035](docs/adr/0035-readonly-mcp-and-oauth-3lo-bindings.md), and [ADR-0036](docs/adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md)) and [`docs/spec/`](docs/spec/).

---

## Getting Started

See [`install/README.md`](install/README.md) for prerequisites, OAuth 2.0 3LO + Auth Manager setup, IAM/IAP configuration, Agent Registry Bindings, local development, and Cloud Run deployment.

---

## Documentation & Repository Map

- **Agent Profiles & Runtime Skills:**
  - [`agents/`](agents/): Declarative Markdown profiles (`copilot.md`, `reviewer.md`) for unmodified `agent-harness`
  - [`skills/`](skills/): 8 runtime skills registered in Agent Registry (`global`)
- **Go Backend, MCP Server & Frontend:**
  - [`cmd/mcp-server/`](cmd/mcp-server/): Read-only Streamable HTTP MCP server binary (`portfolio-copilot-mcp`)
  - [`pkg/README.md`](pkg/README.md): Shared Go packages (`contracts`, `finance`, `market`, `alpaca`, `mcpserver`, `store`, `bigquery`, `documentai`)
  - [`frontend/README.md`](frontend/README.md): Vue 3 TypeScript SPA and Go BFF server (`frontend/server/`)
- **Deployment & Operations:**
  - [`deploy/`](deploy/): Thin Dockerfiles, Cloud Build pipelines, and Cloud Run Knative templates for MCP, Copilot Agent, and Reviewer Agent
  - [`scripts/README.md`](scripts/README.md): Provisioning, deployment, IAM/IAP/binding setup, and test data scripts
  - [`install/README.md`](install/README.md): Complete setup and deployment guide
- **Specifications & Decisions:** [`docs/spec/`](docs/spec/), [`docs/adr/`](docs/adr/), and [`AGENTS.md`](AGENTS.md)

---

## Contributing & License

See [CONTRIBUTING.md](./CONTRIBUTING.md) and [LICENSE](./LICENSE). This demo is **not** an official Google or Google Cloud product.
