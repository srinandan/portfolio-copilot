# Portfolio Copilot Frontend

This directory contains the Vue 3 TypeScript web application and the Go BFF server (`frontend/server/`) that deploys as a single container on Cloud Run.

## Responsibilities

- **Unified web and API host:** Serves the compiled Vue 3 SPA and handles `/api/*` requests in-process for Firestore CRUD, BigQuery CSV ingestion, Document AI W-2 parsing, synchronous onboarding and equity analysis, A2A v1.0 streaming to both Cloud Run agents, OAuth 3LO callback finalization, and fail-closed HITL trade execution.
- **HITL trade governance:** Renders elevated interactive approval cards (`<ApprovalCard />`) with an expanded trade ticket, an **Independent Reviewer Verdict** header over itemized IPS rule checks, inline quantity or rationale editing before you approve an order, and a compact collapsible completed state.
- **OAuth 3LO auto-resume:** Renders an inline authorization card when a bound MCP server requires consent, finalizes credentials through `/auth/callback`, and resumes your pending prompt automatically on return.
- **Fiduciary Editorial Desk design system:** Uses Newsreader for titles and hero figures, Geist with `tabular-nums` for body copy and tables, a slim collapsible portfolio summary bar, and a centered `max-w-4xl` multi-turn Copilot canvas. See [`DESIGN.md`](DESIGN.md) and [ADR-0037](../docs/adr/0037-copilot-first-chat-workspace-and-iap-identity.md).
- **Display identity & per-user IAP isolation (`/api/me`, `auth.go`):** Enforces Cloud Run IAP tenant isolation (`REQUIRE_IAP=true` on Cloud Run), derives the canonical `user_id` from verified IAP `sub`, ignores client-supplied `user_id` parameters, and returns honest empty states on new accounts with direct links to GitHub `testdata/` sample files on `/documents`. See [ADR-0038](../docs/adr/0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md).
- **Application views:**
  - **Dashboard (`/`):** Copilot-first multi-turn workspace with personalized empty state, collapsible top portfolio summary bar (`PortfolioSummaryBar`), live stage progress (`AnalysisProgress`), and elevated HITL approval cards.
  - **Portfolio (`/portfolio`):** Holdings ledger, IPS drift bands (`DriftReportCard`), and synchronous single-ticker equity analysis (`POST /api/analysis/equity`).
  - **Spending (`/spending`):** 30-day income, outflow, savings rate, reserve months, category breakdown, and anomaly alerts.
  - **Documents (`/documents`):** Upload dropzone and ingestion log for bank transaction CSVs and JSON financial snapshots.
  - **Profile and Policy Hub (`/profile`):** 7-tab settings hub updating user demographics, versioned IPS and liabilities records, Document AI parsed Form W-2 records with 1-click income sync, and optional per-user Alpaca Paper Trading API keys (Cloud KMS-encrypted in Firestore per [ADR-0040](../docs/adr/0040-byo-alpaca-paper-keys-and-optional-execution.md)).
  - **Onboarding (`/onboarding`):** Guided wizard prefilled from the active IPS.

## Project Structure

```text
frontend/
├── Dockerfile              # Multi-stage build: Node 24 (SPA) + Go -> distroless static
├── cloudbuild.yaml         # Cloud Build pipeline for Cloud Run deployment
├── Makefile                # Local dev, tests, and deploy targets
├── server/                 # Go BFF server (serves /dist and /api/* in-process)
│   ├── a2a.go              # A2A v1.0 streaming client (Cloud Run IAP) and SSE adapter
│   ├── analysis.go         # Synchronous /api/analysis/equity (pkg/finance + pkg/market)
│   ├── auth.go             # Cloud Run IAP identity extraction, JWT verification, and tenant isolation
│   ├── auth_callback.go    # CSRF-protected /auth/callback proxy to /v1/auth/finalize
│   ├── broker.go           # Optional per-user BYO Alpaca paper key endpoints (/api/broker/alpaca)
│   ├── broker_crypto.go    # Cloud KMS symmetric encrypt/decrypt client (user_id AAD)
│   ├── handlers.go         # Data endpoints (holdings, spending, drift, documents, W-2)
│   ├── hitl.go             # Trusted Go HITL approve/edit/reject gate and Alpaca executor
│   ├── main.go             # Entrypoint and router
│   ├── me.go               # Read-only /api/me display identity (UserProfile + IAP email fallback)
│   ├── middleware.go       # Security headers, recovery, structured logging
│   ├── onboarding.go       # Synchronous /api/onboarding (IPS versioning + audit log)
│   ├── reviewer.go         # Independent A2A v1.0 Reviewer client and fail-closed merge
│   ├── spa.go              # SPA static asset serving and Vue Router history fallback
│   └── telemetry.go        # OpenTelemetry tracing and browser span ingestion
├── DESIGN.md               # Design system specification
├── package.json            # Vue 3, Pinia, Vue Router, Tailwind, Vitest scripts
├── tailwind.config.js      # Color palette, typography scale, spacing tokens
├── vite.config.ts          # Vite config and local dev proxy to :8080
├── vitest.config.ts        # Vitest + jsdom test config and coverage settings
└── src/
    ├── components/         # Reusable UI, approval, dashboard, portfolio, spending cards
    ├── router/             # Vue Router route definitions
    ├── services/           # ApiService HTTP/SSE client and browser tracing
    ├── tests/              # Vitest + @testing-library/vue test suites
    ├── types/              # TypeScript contracts matching backend schemas
    └── views/              # Top-level page views
```

## Prerequisites

- Node.js 24+
- Go 1.27.5+

## Local Development

Run commands from the `frontend/` directory:

```bash
cd frontend

# Build the SPA and serve both UI and API from Go on http://localhost:8080
make local-server

# Run Vite with hot-module reloading on http://localhost:5173 (proxying /api to :8080)
make local
```

## Build and Test

```bash
# Run all Vue and Go server unit tests
make test

# Run composite TypeScript typecheck and production bundle build
make build
```

## Deployment

The multi-stage `Dockerfile` builds static UI assets in `node:24-alpine`, compiles `./frontend/server` in Go, and ships both inside `gcr.io/distroless/static-debian13:nonroot` listening on port `8080`.

```bash
make deploy
```

`make deploy` submits `frontend/cloudbuild.yaml` to Cloud Build and deploys `portfolio-copilot-frontend` to Cloud Run.

## Related Documentation

- [Functional specification](../docs/spec/01-functional.md)
- [Architecture specification](../docs/spec/02-architecture.md)
- [Data contracts](../docs/spec/03-contracts.md)
- [Architecture Decision Records](../docs/adr/)
