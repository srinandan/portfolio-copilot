# ADR-0036: Two-Agent A2A Architecture and Go HITL Gate

## Status

Accepted. Amended by [ADR-0041](0041-agent-harness-v09-structured-outputs.md) (structured A2A `DataPart` outputs) and [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md) (renaming the reviewer to `portfolio-copilot-reviewer-agent` and splitting the MCP server into `advisory` and `spending`). Extends [ADR-0011](0011-least-privilege-identities.md), [ADR-0013](0013-authenticated-cloud-run.md), [ADR-0017](0017-unified-gateway-and-frontend.md), [ADR-0018](0018-streaming-progress-events.md), and [ADR-0034](0034-agent-harness-cloud-run-and-go-core.md).

## Context

Portfolio Copilot separates three responsibilities across distinct trust boundaries:

1. Drafting portfolio analysis and trade proposals (`portfolio-copilot-agent`).
2. Auditing drafted proposals against the active Investment Policy Statement (`portfolio-reviewer-agent`).
3. Enforcing human approval, executing paper trades via Alpaca, and writing immutable audit logs (`frontend/server/`).

In the archived Python implementation, all three ran inside one Agent Runtime process. Moving to Cloud Run lets us isolate the copilot and reviewer into separate services with distinct SPIFFE Agent Identities while keeping the Vue 3 SPA contract intact.

## Decision

1. **Two Cloud Run A2A v1.0 services behind Native Cloud Run IAP:**
   - `portfolio-copilot-agent` (`agents/copilot.md`) discovers executor skills from Agent Registry, invokes bound MCP servers through Auth Manager 3LO, and emits drafted trades inside a fenced `hitl_proposal` JSON block.
   - `portfolio-reviewer-agent` (`agents/reviewer.md`) runs with its own SPIFFE Agent Identity, no BigQuery access, no write access, and direct read-only Cloud Run IAM access (`X-Serverless-Authorization`) to `portfolio-copilot-mcp`. It audits drafted actions and emits a fenced `reviewer_verdict` JSON block.
   - Both services enable Native Cloud Run IAP (`run.googleapis.com/iap-enabled`). The binding scripts grant `roles/run.invoker` to the IAP service agent, grant `roles/iap.httpsResourceAccessor` to `portfolio-copilot-frontend-sa`, register the service account's `oauth2ClientId` in IAP `programmaticClients`, and grant scoped `roles/aiplatform.agentContextEditor` on the passive GEAP ReasoningEngine.
2. **Go BFF owns orchestration, review merging, HITL, and execution:**
   - `frontend/server/a2a.go` calls `portfolio-copilot-agent` over A2A v1.0 (`POST /a2a`, `SendStreamingMessage`) using an OIDC ID token minted for `AGENT_IAP_AUDIENCE`, prepends `[Context: user_id=<id>]` for MCP scoping, adapts A2A frames (`task`, `statusUpdate`, `artifactUpdate`, `TASK_STATE_AUTH_REQUIRED`) into the SPA's SSE stream, stages `hitl_proposal` actions in Firestore as `pending_approval`, and writes correlated audit entries (`a2a_task_id`, `geap_session_id`, `trace_id`).
   - `frontend/server/reviewer.go` runs deterministic IPS checks (`pkg/finance.CheckAllRules`) locally, invokes `portfolio-reviewer-agent` over A2A v1.0 (`REVIEWER_AGENT_URL`), and merges both verdicts fail-closed: the LLM reviewer can veto a proposal or append qualitative findings, cannot override a deterministic Go rule failure, and fails closed on any reviewer outage or malformed response. It records a `REVIEW_COMPLETED` audit entry with `reviewer_task_id`.
   - `frontend/server/hitl.go` handles `POST /api/plan/resume` (`approve`, `edit`, or `reject`) in trusted Go: it verifies the `pending_approval` guard to prevent double execution, re-runs `pkg/finance.CheckAllRules` on approved or edited payloads, calls `pkg/alpaca.PaperExecutor.SubmitOrder` using Alpaca secrets mounted exclusively on `portfolio-copilot-frontend`, and writes immutable Firestore audit entries (`APPROVAL_GRANTED`, `APPROVAL_REJECTED`, `ACTION_EXECUTED`, `ACTION_FAILED`).

## Consequences

- **Service-level segregation of duties:** `portfolio-copilot-agent`, `portfolio-reviewer-agent`, `portfolio-copilot-mcp`, and `portfolio-copilot-frontend` operate as four Cloud Run services with separate IAM identities and narrow blast radius.
- **Stable SPA wire contract:** Preserving the SSE frame structure (`progress`, `auth_required`, `hitl_approval_request`, `content.parts[].text`) kept UI changes minimal during the backend migration.
- **Direct distributed tracing:** `otelhttp` propagates W3C `traceparent` from browser spans through `frontend/server`, both agents, and `portfolio-copilot-mcp`.
