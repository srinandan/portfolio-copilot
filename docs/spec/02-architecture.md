# Architecture

Portfolio Copilot runs as five core least-privilege Cloud Run services (plus an optional sixth service, `portfolio-copilot-gchat`) backed by Agent Registry, Agent Identity Auth Manager, GEAP Sessions, Model Armor, Firestore, and BigQuery. See [ADR-0034](../adr/0034-agent-harness-cloud-run-and-go-core.md), [ADR-0035](../adr/0035-readonly-mcp-and-oauth-3lo-bindings.md), [ADR-0036](../adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md), [ADR-0037](../adr/0037-copilot-first-chat-workspace-and-iap-identity.md), [ADR-0038](../adr/0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [ADR-0039](../adr/0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md), [ADR-0040](../adr/0040-byo-alpaca-paper-keys-and-optional-execution.md), [ADR-0041](../adr/0041-agent-harness-v09-structured-outputs.md), [ADR-0042](../adr/0042-domain-scoped-mcp-servers-and-bq-obo.md), [ADR-0043](../adr/0043-multi-user-standalone-gchat-3lo-obo.md), and [ADR-0044](../adr/0044-minimal-custom-iam-roles-and-appid-labeling.md) for the governing design decisions. The historical Python ADK and Agent Runtime stack is archived on branch `agent-runtime` (tag `v0.5-agent-runtime-archive`).

## Stack Summary

| Layer | Implementation | ADR |
|---|---|---|
| Agent runtime | Unmodified base agent runtime on Cloud Run with declarative Markdown profiles (`agents/*.md`). | [0034](../adr/0034-agent-harness-cloud-run-and-go-core.md) |
| Copilot agent | `portfolio-copilot-agent` (`agents/copilot.md`), dynamic Agent Registry skill discovery, and Agent Registry Bindings with Auth Manager 3LO. | [0004](../adr/0004-dynamic-planning-over-fixed-pipeline.md), [0034](../adr/0034-agent-harness-cloud-run-and-go-core.md), [0035](../adr/0035-readonly-mcp-and-oauth-3lo-bindings.md) |
| Reviewer agent | `portfolio-copilot-reviewer-agent` (`agents/reviewer.md`), separate read-only Cloud Run A2A service with Cloud Run IAM plus BFF-signed short-lived `scope_token` access to `portfolio-copilot-advisory-mcp`. | [0036](../adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md), [0039](../adr/0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md) |
| Governance and HITL | Independent reviewer A2A plus fail-closed Go IPS rule engine (`pkg/finance.CheckAllRules`), server-side quote recomputation, persisted Reviewer verdict enforcement, transactional Go BFF HITL gate (`frontend/server/hitl.go`), Alpaca paper executor, and Model Armor guardrails. | [0025](../adr/0025-model-armor-floor-settings.md), [0036](../adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md), [0039](../adr/0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md) |
| Financial math and MCP | Shared Go packages (`pkg/finance`, `pkg/market`, `pkg/alpaca`), exposed read-only via dual-mode `cmd/mcp-server`: advisory MCP (`portfolio-copilot-advisory-mcp`, 6 tools) and spending MCP (`portfolio-copilot-spending-mcp`, 4 tools). | [0034](../adr/0034-agent-harness-cloud-run-and-go-core.md), [0035](../adr/0035-readonly-mcp-and-oauth-3lo-bindings.md), [0042](../adr/0042-domain-scoped-mcp-servers-and-bq-obo.md) |
| Analytical data | BigQuery (`portfolio_copilot.checking_transactions`) with `user_email` Row-Level Access Policies (`SESSION_USER()`), Go CSV streaming inserter (`pkg/bigquery`), and `portfolio-copilot-spending-mcp` (SA `dryRun` + user 3LO OBO `jobs.query`). | [0002](../adr/0002-bigquery-plus-firestore-split.md), [0029](../adr/0029-bigquery-sql-scoping-and-hardening.md), [0038](../adr/0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [0042](../adr/0042-domain-scoped-mcp-servers-and-bq-obo.md) |
| Transactional data | Firestore (IPS, holdings, liabilities, profiles, W-2s, proposed actions, audit log) via `pkg/store` (read/write in BFF, read-only in MCP). | [0002](../adr/0002-bigquery-plus-firestore-split.md), [0035](../adr/0035-readonly-mcp-and-oauth-3lo-bindings.md) |
| Market fundamentals | Go `pkg/market` SEC EDGAR XBRL client, TTL cache, and Alpaca paper quote provider. | [0028](../adr/0028-equity-research-and-suitability-advisory-analysis.md), [0034](../adr/0034-agent-harness-cloud-run-and-go-core.md) |
| Session state and memory | Passive GEAP ReasoningEngine Sessions and Memory Bank with scoped `roles/aiplatform.agentContextEditor`. | [0034](../adr/0034-agent-harness-cloud-run-and-go-core.md), [0036](../adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md) |
| Edge auth and OBO | Native Cloud Run IAP (`REQUIRE_IAP=true` + verified `IAP_JWT_AUDIENCE`, same-origin CSRF middleware, user-bound A2A sessions and `/auth/callback`), Auth Manager 3LO PKCE (`portfolio-copilot-google-3lo`), 3LO OBO + `REVIEWER_SCOPE_HMAC_KEY` scoped headless enforcement in `portfolio-copilot-advisory-mcp`, and `X-Serverless-Authorization` Cloud Run IAM. | [0013](../adr/0013-authenticated-cloud-run.md), [0035](../adr/0035-readonly-mcp-and-oauth-3lo-bindings.md), [0036](../adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md), [0038](../adr/0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [0039](../adr/0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md) |
| Web host and BFF | Vue 3 TypeScript SPA hosted by the Go BFF (`frontend/server`) on Cloud Run. | [0003](../adr/0003-standalone-ui-not-agentspace.md), [0017](../adr/0017-unified-gateway-and-frontend.md) |
| Google Chat adapter *(optional)* | Private `portfolio-copilot-gchat` (`agent-harness-gchat`) calling `portfolio-copilot-agent` over A2A v1.0 with per-user `sa_jwt` 3LO OBO assertions and OTel tracing. | [0043](../adr/0043-multi-user-standalone-gchat-3lo-obo.md) |
| Paper execution | Go `pkg/alpaca` paper-only executor invoked exclusively by `frontend/server/hitl.go` after human sign-off. | [0034](../adr/0034-agent-harness-cloud-run-and-go-core.md), [0036](../adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md) |

## Data Layer

- **BigQuery:** Stores checking transactions (`portfolio_copilot.checking_transactions`) for SQL aggregation and anomaly analysis. `frontend/server` streams CSV uploads with deduplication via `pkg/bigquery`.
- **Firestore:** Stores transactional and versioned documents: active and superseded IPS records, holdings, liabilities, user profiles, masked Form W-2 records, proposed actions, and the append-only audit log.
- **SEC EDGAR and Alpaca quotes:** `pkg/market` fetches public XBRL fundamentals from `data.sec.gov` with an in-memory TTL cache and reads paper quotes from Alpaca (with offline mocks for tests). The synchronous `POST /api/analysis/equity` endpoint exposes DCF valuation and IPS suitability scoring directly from Go.
- **GEAP Sessions and Memory Bank:** Stores conversation state and long-term soft recall for both Cloud Run agents without mixing soft memory with authoritative Firestore records.

## Service Topology

```mermaid
flowchart TD
    UI["Vue 3 + TypeScript SPA"]
    BFF["portfolio-copilot-frontend (Go BFF on Cloud Run)"]
    GChat["portfolio-copilot-gchat (Optional Chat Adapter)"]
    Copilot["portfolio-copilot-agent (Cloud Run, IAP)"]
    Reviewer["portfolio-copilot-reviewer-agent (Cloud Run, IAP)"]
    MCP["portfolio-copilot-advisory-mcp (Go MCP, Advisory RO)"]
    SpendingMCP["portfolio-copilot-spending-mcp (Go MCP, Spending RO)"]
    Registry[("Agent Registry (Skills and Bindings)")]
    AuthMgr[("Auth Manager (3LO PKCE)")]
    Firestore[("Cloud Firestore")]
    BigQuery[("BigQuery")]
    DocAI[("Document AI")]
    Alpaca[("Alpaca Paper API")]
    ModelArmor[("Model Armor + GEAP Sessions")]

    UI <-->|"HTTP JSON and SSE"| BFF
    BFF <-->|"A2A v1.0 over IAP"| Copilot
    GChat <-.->|"A2A v1.0 over IAP + sa_jwt"| Copilot
    BFF <-->|"A2A v1.0 over IAP"| Reviewer
    BFF <-->|"Read/Write CRUD and Audit"| Firestore
    BFF -->|"CSV Ingestion and Reports"| BigQuery
    BFF -->|"W-2 Parsing"| DocAI
    BFF -->|"Paper Orders (Post-HITL)"| Alpaca

    Copilot <-->|"Dynamic Skill Discovery"| Registry
    Copilot <-->|"3LO Token Vault"| AuthMgr
    Copilot -->|"3LO OBO + Cloud Run IAM"| MCP
    Copilot -->|"3LO OBO (bigquery.readonly) + Cloud Run IAM"| SpendingMCP
    Reviewer -->|"Cloud Run IAM + Signed scope_token"| MCP
    Copilot <--> ModelArmor
    Reviewer <--> ModelArmor
    MCP -->|"Viewer-Only Reads"| Firestore
    SpendingMCP -->|"SA dryRun + User 3LO jobs.query"| BigQuery
```

## Deployment Identities

Each service runs under its own least-privilege identity ([ADR-0011](../adr/0011-least-privilege-identities.md)):

- **`portfolio-copilot-frontend-sa`:** Holds custom role `portfolio_copilot_frontend_fs` (conditioned on `databases/(default)`), project-level `portfolio_copilot_bq_job`, dataset-scoped `portfolio_copilot_bq_rw`, `portfolio_copilot_trace_writer`, Document AI user access, Cloud KMS `roles/cloudkms.cryptoKeyEncrypterDecrypter` on `user-broker-credentials` (optional per-user Alpaca paper keys per [ADR-0040](../adr/0040-byo-alpaca-paper-keys-and-optional-execution.md)), Secret Manager access to `REVIEWER_SCOPE_HMAC_KEY` (to mint 5-minute user-scoped Reviewer MCP tokens), and IAP `httpsResourceAccessor` (`programmaticClients`) to invoke both agent services.
- **`portfolio-copilot-advisory-sa`:** Holds only custom role `portfolio_copilot_advisory_fs` (`datastore.entities.get`, `datastore.entities.list`, conditioned on `databases/(default)`), custom role `portfolio_copilot_trace_writer` (`cloudtrace.traces.patch`), and Secret Manager access to `REVIEWER_SCOPE_HMAC_KEY` (to verify BFF-minted headless Reviewer scope tokens). It has no write permissions, no BigQuery roles, and no Alpaca secrets.
- **`portfolio-copilot-spending-sa`:** Holds only project-level custom role `portfolio_copilot_bq_job` (`bigquery.jobs.create`), dataset-scoped custom role `portfolio_copilot_bq_meta` (`bigquery.datasets.get`), table-scoped custom role `portfolio_copilot_bq_table_reader` (`bigquery.tables.get`, `bigquery.tables.getData` on `checking_transactions`), and custom role `portfolio_copilot_trace_writer` (`cloudtrace.traces.patch`). It has zero Firestore roles, zero `REVIEWER_SCOPE_HMAC_KEY` access, and no BigQuery Row Access Policy on `checking_transactions` (it sees 0 rows during `dryRun`).
- **`portfolio-copilot-agent` SPIFFE Agent Identity:** Holds Agent Registry viewer, scoped GEAP context editor, Model Armor user, telemetry writer, `roles/run.invoker` on `portfolio-copilot-advisory-mcp` and `portfolio-copilot-spending-mcp`, and `roles/agentidentity.user` on `portfolio-copilot-google-3lo`.
- **`portfolio-copilot-reviewer-agent` SPIFFE Agent Identity:** Holds Agent Registry viewer, scoped GEAP context editor, Model Armor user, telemetry writer, and `roles/run.invoker` on `portfolio-copilot-advisory-mcp`. It has no BigQuery, write, or brokerage access.
- **`portfolio-copilot-gchat-sa` (optional):** Dedicated runtime identity for `portfolio-copilot-gchat`. Holds `roles/telemetry.writer`, `roles/logging.logWriter`, `roles/serviceusage.serviceUsageConsumer`, IAP `httpsResourceAccessor` (`programmaticClients`) on `portfolio-copilot-agent`, and (when `GCHAT_USER_ASSERTION_MODE=sa_jwt`) resource-level `roles/iam.serviceAccountTokenCreator` on itself to mint short-lived per-user assertions.
- **`portfolio-copilot-seed-sa`:** Zero-privilege service account identity that owns seeded test fixtures in Firestore and BigQuery (`scripts/load_test_data.sh`), demonstrating that service-account-owned data remains invisible to human IAP callers.

## Streaming and OAuth Flow

The Go BFF (`frontend/server/a2a.go`) invokes `portfolio-copilot-agent` over A2A v1.0 (`POST /a2a`, `SendStreamingMessage`) and adapts A2A frames into the SPA's SSE contract:

- **Progress events (`kind: "progress"`):** Advisory stage updates rendered by `AnalysisProgress.vue` during tool execution. They carry no governance authority.
- **3LO consent (`kind: "auth_required"`):** When Auth Manager requires user consent, `frontend/server/a2a.go` caches the pending consent metadata server-side and emits a structured authorization prompt. After Google sign-in redirects to `/auth/callback`, `frontend/server/auth_callback.go` confirms via a CSRF-protected form, calls `POST /v1/auth/finalize` as `portfolio-copilot-frontend-sa`, and redirects to `/?auth_finalized=1` so the UI automatically resumes the pending prompt.
- **Distributed tracing:** `frontend/src/services/tracing.ts`, `otelhttp`, and the optional `portfolio-copilot-gchat` adapter propagate W3C `traceparent` headers across browser/Chat spans, `portfolio-copilot-frontend`, both Cloud Run agents, `portfolio-copilot-advisory-mcp`, and `portfolio-copilot-spending-mcp` into Cloud Trace.

## Governance Flow

Proposed financial actions pass through three deterministic stages in trusted Go before any brokerage call occurs:

```mermaid
graph TD
    A["portfolio-copilot-agent drafts hitl_proposal"] --> B["Go BFF runs pkg/finance.CheckAllRules"]
    B --> C["Go BFF calls portfolio-copilot-reviewer-agent over A2A"]
    C --> D["Fail-Closed Verdict Merge"]
    D --> E["Vue ApprovalCard (Human Approve / Edit / Reject)"]
    E -->|Approve or Edit| F["Go BFF re-checks IPS rules and submits Alpaca paper order"]
    E -->|Reject| G["Firestore Audit Log: APPROVAL_REJECTED"]
    F --> H["Firestore Audit Log: ACTION_EXECUTED"]
```

1. **Server-side valuation, deterministic IPS floor, and independent reviewer:** When `frontend/server/a2a.go` extracts a `hitl_proposal` JSON block, the BFF mints a fresh server-side `action_id`, recomputes `estimated_price_usd` and `estimated_value_usd` from authoritative quotes (failing closed on missing quotes), persists via non-overwriting `CreateProposedAction`, and calls `frontend/server/reviewer.go` to run `pkg/finance.CheckAllRules` locally and invoke `portfolio-copilot-reviewer-agent` over A2A v1.0 with a BFF-signed `scope_token`. The merge is fail-closed: the LLM reviewer can veto a trade or add findings, cannot override a deterministic Go rule failure, and any reviewer outage fails closed.
2. **Human approval gate:** `frontend/server` persists `review_overall_pass` and `reviewer_verdict_id` on the staged `pending_approval` action and streams `hitl_approval_request` to `<ApprovalCard />`. Users can approve (disabled when compliance review fails), edit quantity or rationale, or reject the proposal.
3. **Paper execution gate:** `frontend/server/hitl.go` verifies strict tenant ownership (`action.UserID == caller.UserID`), enforces persisted `review_overall_pass == true` (re-running full review on edits), recomputes notional valuation, re-runs `pkg/finance.CheckAllRules`, atomically claims `pending_approval -> approved` inside a Firestore transaction (`ClaimProposedActionForExecution`), submits an idempotent paper order through `pkg/alpaca.PaperExecutor`, and appends immutable audit entries in Firestore.
