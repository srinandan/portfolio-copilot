# ADR-0036: Two-Agent Cloud Run A2A v1.0 Architecture and Trusted Go HITL Execution Gate

## Status
Accepted. Extends [ADR-0011](0011-least-privilege-identities.md), [ADR-0013](0013-authenticated-cloud-run.md), [ADR-0017](0017-unified-gateway-and-frontend.md), [ADR-0018](0018-streaming-progress-events.md), and [ADR-0034](0034-agent-harness-cloud-run-and-go-core.md).

## Context
Portfolio Copilot requires strict segregation of duties between:
1. Reasoning and drafting investment actions (`portfolio-copilot-agent`),
2. Independently auditing drafted actions against the user's Investment Policy Statement (`portfolio-reviewer-agent`), and
3. Enforcing human-in-the-loop (HITL) approval, executing paper trades via Alpaca, and recording immutable audit trails (`frontend/server/`).

In the legacy Python stack, all three lived inside a single Vertex AI Agent Runtime process. Moving to `agent-harness` on Cloud Run lets us separate the planner/drafter and the reviewer into distinct Cloud Run services with independent SPIFFE Agent Identities while keeping the Vue 3 SPA contract unchanged.

## Decision

1. **Two Independent Cloud Run A2A v1.0 Services Behind Native Cloud Run IAP:**
   - `portfolio-copilot-agent` (`agents/copilot.md`): Discovers the 7 executor skills dynamically from Agent Registry (`global`), connects to `portfolio-copilot-mcp` and `bigquery` OneMCP via Agent Registry Bindings + Auth Manager 3LO, and emits drafted trades inside one canonical ```` ```hitl_proposal ```` fenced JSON block.
   - `portfolio-reviewer-agent` (`agents/reviewer.md`): Separate Cloud Run service with its own SPIFFE Agent Identity, zero BigQuery access, zero write access, and read-only Cloud Run IAM access (`X-Serverless-Authorization`) to `portfolio-copilot-mcp`. Audits drafted `ProposedAction` payloads and emits one canonical ```` ```reviewer_verdict ```` fenced JSON block.
   - Both services enable Native Cloud Run IAP (`run.googleapis.com/iap-enabled: "true"`). `scripts/setup_copilot_bindings.sh` and `scripts/setup_reviewer_bindings.sh` grant `roles/run.invoker` to the IAP service agent (`service-<PROJECT_NUMBER>@gcp-sa-iap.iam.gserviceaccount.com`), grant `roles/iap.httpsResourceAccessor` to `portfolio-copilot-frontend-sa`, and register the service account's `oauth2ClientId` in IAP `accessSettings.oauthSettings.programmaticClients`.
   - Both services receive `roles/aiplatform.agentContextEditor` scoped directly to the passive GEAP ReasoningEngine (`agent-harness-state`) for Sessions persistence.

2. **Go BFF (`frontend/server/`) Owns A2A Orchestration, Defense-in-Depth Review, HITL, and Execution:**
   - `frontend/server/a2a.go`: Calls `portfolio-copilot-agent` over A2A v1.0 (`POST /a2a`, `SendStreamingMessage`, `A2A-Version: 1.0`), authenticates with an OIDC ID token minted for `AGENT_IAP_AUDIENCE`, prepends `[Context: user_id=<id>]` for MCP scoping, translates A2A stream events (`task`, `statusUpdate`, `artifactUpdate`, `TASK_STATE_AUTH_REQUIRED`) into the existing Vue SPA SSE protocol (zero Vue UI changes), extracts `hitl_proposal` JSON, stages `ProposedAction` in Firestore (`pending_approval`), and writes correlated `ACTION_PROPOSED` / `APPROVAL_REQUESTED` audit logs (`a2a_task_id`, `geap_session_id`, `trace_id`).
   - `frontend/server/reviewer.go`: When a `hitl_proposal` is extracted, runs deterministic Go IPS compliance checks (`pkg/finance.CheckAllRules`) as an unbreakable floor, invokes `portfolio-reviewer-agent` over A2A v1.0 (`REVIEWER_AGENT_URL`), and merges both verdicts **fail-closed**:
     - The LLM Reviewer can veto a trade (`overall_pass = false`) or append qualitative findings, but can **never** override a deterministic Go rule failure.
     - Any Reviewer outage, timeout, HTTP error, or malformed output fails closed (`overall_pass = false`, `reviewer_service_availability` failed check).
     - Appends an immutable `REVIEW_COMPLETED` audit entry with `reviewer_task_id`.
   - `frontend/server/hitl.go`: Handles `POST /api/plan/resume` (`approve`, `edit` supporting Vue's nested `changes.*` payload, or `reject`) strictly in trusted Go:
     - Enforces `pending_approval` state guard (prevents double-submission or mutating terminal actions).
     - Re-runs fail-closed `pkg/finance.CheckAllRules` on both `approve` and `edit` before calling `pkg/alpaca.PaperExecutor.SubmitOrder`.
     - Mounts `ALPACA_API_KEY_ID` and `ALPACA_API_SECRET` from Secret Manager exclusively on `portfolio-copilot-frontend` (neither agent service holds brokerage credentials).
     - Records immutable `APPROVAL_GRANTED`, `APPROVAL_REJECTED`, `ACTION_EXECUTED`, and `ACTION_FAILED` audit entries in Firestore.

## Consequences

- **True service-level segregation of duties:** `portfolio-copilot-agent`, `portfolio-reviewer-agent`, `portfolio-copilot-mcp`, and `portfolio-copilot-frontend` run as four distinct Cloud Run services with separate IAM identities and minimal blast radius.
- **Zero Vue SPA churn:** Preserving the SSE contract (`progress`, `hitl_approval_request`, `content.parts[].text`) let the entire backend architecture migrate without rewriting the frontend UI.
- **End-to-end distributed tracing:** `otelhttp` propagates W3C `traceparent` directly from browser spans -> `frontend/server` -> `portfolio-copilot-agent` / `portfolio-reviewer-agent` -> `portfolio-copilot-mcp` without the legacy Vertex `:streamQuery` body workaround.
