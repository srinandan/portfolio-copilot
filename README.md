# Portfolio Copilot

[![CI](https://github.com/srinandan/portfolio-copilot/actions/workflows/ci.yml/badge.svg)](https://github.com/srinandan/portfolio-copilot/actions/workflows/ci.yml)
[![OSV-Scanner](https://github.com/srinandan/portfolio-copilot/actions/workflows/osv-scanner.yml/badge.svg)](https://github.com/srinandan/portfolio-copilot/actions/workflows/osv-scanner.yml)
[![CodeQL](https://github.com/srinandan/portfolio-copilot/actions/workflows/codeql.yml/badge.svg)](https://github.com/srinandan/portfolio-copilot/actions/workflows/codeql.yml)
[![Release](https://img.shields.io/github/v/tag/srinandan/portfolio-copilot?label=version)](https://github.com/srinandan/portfolio-copilot/tags)
[![License](https://img.shields.io/github/license/srinandan/portfolio-copilot)](./LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/srinandan/portfolio-copilot?filename=go.mod)](./go.mod)
[![Node Version](https://img.shields.io/badge/node-24+-green.svg)](./frontend/package.json)

Portfolio Copilot is a personal finance and investment governance reference implementation built on Cloud Run, Agent Registry, Agent Identity Auth Manager, a Go deterministic backend, and a Vue 3 TypeScript web application.

When you submit a goal, the copilot agent discovers authorized skills from Agent Registry, calls a read-only Go MCP server and BigQuery OneMCP for authoritative calculations, and sends drafted trade proposals to the Go BFF. Before you approve a paper trade, an independent Cloud Run reviewer agent and a fail-closed Go compliance engine audit the proposal against your Investment Policy Statement (IPS).

> **Archive note:** The legacy Python ADK and Agent Runtime implementation lives on branch [`agent-runtime`](https://github.com/srinandan/portfolio-copilot/tree/agent-runtime) (tag `v0.5-agent-runtime-archive`).
>
> **Disclaimer:** This repository is an educational reference implementation. It does not provide financial advice, and trade execution connects exclusively to Alpaca's paper trading sandbox.

## Capabilities

- **Declarative agent packaging:** Both Cloud Run agent services layer Markdown agent profiles directly on the base runtime from [`srinandan/agent-harness`](https://github.com/srinandan/agent-harness).
- **Dynamic skill discovery:** All 8 runtime skills live in Agent Registry. Adding, updating, or revoking a skill takes effect on the next turn without redeploying containers.
- **Read-only MCP server:** The dedicated Cloud Run MCP service exposes 7 deterministic portfolio math and inspection tools under a viewer-only service account with no write access or brokerage secrets.
- **Delegated OAuth 3LO bindings & end-to-end tenant isolation:** The Go BFF binds every `/api/*` request to the caller's verified Cloud Run IAP identity (`REQUIRE_IAP=true`), `portfolio-copilot-advisory-mcp` verifies 3LO OBO bearer tokens against requested `user_id` (`ENFORCE_OBO_AUTH=true`), and BigQuery enforces Row-Level Access Policies (`SESSION_USER()`) on `checking_transactions` so service-account seeded data and other users' data remain strictly invisible. See [ADR-0038](docs/adr/0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md).
- **Two-agent segregation of duties & optional BYO paper execution:** An independent read-only reviewer agent and a fail-closed Go IPS rule engine audit drafted trades before they reach the human approval card, surfaced in a Copilot-first multi-turn workspace with an explicit Independent Reviewer Verdict and a collapsible portfolio summary bar. Alpaca is purely optional and never required for analysis, review, or trade drafting; users who want to execute approved paper trades connect their own Alpaca paper API key in **Profile -> Brokerage**, encrypted per user via Cloud KMS (`user_id` AAD) and stored base64-encoded in Firestore by the trusted Go BFF ([ADR-0040](docs/adr/0040-byo-alpaca-paper-keys-and-optional-execution.md)).
- **Document and data ingestion:** The backend streams bank transaction CSVs into BigQuery with deduplication, stores versioned IPS and portfolio snapshots in Firestore, and parses Form W-2 PDFs with Document AI using automatic SSN masking.
- **Advisory equity research:** A synchronous Go endpoint computes DCF valuations from SEC EDGAR fundamentals and evaluates suitability against the active IPS.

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
 │  • Synchronous /api/onboarding & /api/analysis/equity (Go finance & market packages)   │
 │  • A2A v1.0 streaming client (Cloud Run IAP) + Fail-Closed Go HITL & Alpaca Gate       │
 └───────┬──────────────────────────┬──────────────────────────┬──────────────────────────┘
         │                          │ A2A v1.0 (IAP)           │ A2A v1.0 (IAP)
         │ Firestore R/W,           ▼                          ▼
         │ BQ Insert,   ┌───────────────────────┐  ┌──────────────────────────────────┐
         │ DocAI,       │portfolio-copilot-agent│  │ portfolio-copilot-reviewer-agent │
         │ Alpaca Paper │ • Copilot profile     │  │ • Reviewer profile               │
         │              │ • Cloud Run Sandbox   │  │ • Read-only critic               │
         │              │ • Model Armor + GEAP  │  │ • Model Armor + GEAP             │
         │              └───┬───────────┬───────┘  └────────────┬─────────────────────┘
         │                  │           │                       │
         │   Agent Registry │   Bindings│ (3LO OBO +            │ Direct Cloud Run IAM
         │   Skills (global)│   Cloud Run IAM)                  │ (Cloud Run IAM)
         │                  │           ├───────────────────────┴─────────┐
         │                  │           ▼                                 ▼
         │                  │  ┌──────────────────────────────┐ ┌─────────────────────┐
         │                  │  │portfolio-copilot-advisory-mcp│ │  BigQuery OneMCP    │
         │                  │  │(Go Cloud Run MCP, RO)        │ │bigquery.googleapis  │
         │                  │  │• Viewer-only SA              │ │.com/mcp (3LO OBO)   │
         │                  │  └──────────┬───────────────────┘ └─────────────────────┘
         ▼                  ▼             ▼
 ┌────────────────────────────────────────────────────────────────────────────────────────┐
 │  Google Cloud Data & Governance: Firestore, BigQuery, Document AI, Agent Registry,     │
 │  Agent Identity Auth Manager (3LO PKCE), Model Armor, GEAP Sessions, Cloud Trace       │
 └────────────────────────────────────────────────────────────────────────────────────────┘
```

Read the [Architecture Decision Records](docs/adr/) and [system specifications](docs/spec/) for detailed design contracts and tradeoff history.

## Getting Started

Follow the [install and deployment guide](install/README.md) for prerequisites, OAuth 2.0 3LO setup, IAM and IAP bindings, local development, and Cloud Run deployment.

## Repository Map

| Directory | Purpose |
|---|---|
| [`agents/`](agents/) | Declarative Markdown profiles for the copilot and reviewer agents. |
| [`skills/`](skills/) | 8 runtime skills registered in Agent Registry. |
| [`cmd/mcp-server/`](cmd/mcp-server/) | Read-only Streamable HTTP MCP server binary. |
| [`pkg/`](pkg/README.md) | Shared Go packages for contracts, financial math, market data, Alpaca paper trading, MCP tools, Firestore, BigQuery, and Document AI. |
| [`frontend/`](frontend/README.md) | Vue 3 TypeScript web application and Go BFF server. |
| [`deploy/`](deploy/) | Container build definitions, Cloud Build pipelines, and Cloud Run service templates. |
| [`scripts/`](scripts/README.md) | Provisioning, deployment, binding, and fixture loading scripts. |
| [`docs/`](docs/spec/) | Functional specs, architecture docs, contracts, and ADRs. |

## Contributing

Read [CONTRIBUTING.md](./CONTRIBUTING.md) and [LICENSE](./LICENSE) before opening a pull request. This repository is not an official Google or Google Cloud product.
