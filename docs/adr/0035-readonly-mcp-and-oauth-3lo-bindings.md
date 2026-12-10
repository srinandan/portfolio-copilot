# ADR-0035: Read-Only Go Cloud Run MCP Server, OAuth 2.0 3LO Auth Manager, and Agent Registry Bindings

## Status
Accepted. Supersedes [ADR-0023](0023-firestore-mcp-orchestrator.md). Extends [ADR-0011](0011-least-privilege-identities.md) and [ADR-0024](0024-bigquery-mcp-orchestrator.md).

## Context
Once the Python orchestrator was retired in favor of `agent-harness` on Cloud Run (ADR-0034), the agent needed governed, deterministic access to:
1. Portfolio Firestore state (active IPS, holdings, liabilities, spending/drift reports) and deterministic financial math (`pkg/finance`, `pkg/market`).
2. Checking transaction analytics in BigQuery (`portfolio_copilot.checking_transactions`).

Giving the agent direct Firestore write credentials or Alpaca brokerage secrets violates least privilege and allows prompt injection to bypass HITL trade governance. At the same time, Agent Gateway for Cloud Run is not yet available, so MCP transport and authentication must use native Google Cloud IAM, Agent Registry, and Agent Identity Auth Manager.

## Decision

1. **Dedicated Read-Only Go Cloud Run MCP Server (`portfolio-copilot-mcp`):**
   - Implemented in `pkg/mcpserver/` and `cmd/mcp-server/` using `modelcontextprotocol/go-sdk` (Streamable HTTP at `/mcp`).
   - Exposes 7 read-only tools with flat JSON Schemas (no `$defs`/`$ref` indirection; total tool spec ~3.4 KB, well under Agent Registry's 10 KB limit): `get_portfolio_snapshot`, `calculate_portfolio_drift`, `draft_rebalance_action`, `analyze_equity`, `assess_suitability`, `calculate_spending_metrics`, and `evaluate_ips_rules`.
   - Runs as dedicated least-privilege service account `portfolio-copilot-mcp-sa` with only `roles/datastore.viewer` and `roles/cloudtrace.agent`. Zero Firestore write permissions, zero BigQuery roles, zero Alpaca secrets.
   - Deployed privately on Cloud Run (`--no-allow-unauthenticated`). Only the agent services' SPIFFE Agent Identities (`portfolio-copilot-agent` and `portfolio-reviewer-agent`) hold `roles/run.invoker`.

2. **Explicit Agent Registry Tool-Spec Registration for Custom Cloud Run MCPs:**
   - Registered via `scripts/register_mcp.sh` (`make register-mcp`) using `gcloud agent-registry services create --mcp-server-spec-type=tool-spec` populated from `go run ./cmd/mcp-server --print-tool-spec`.
   - We explicitly do **not** use `--functional-type=MCP_SERVER` auto-ingestion for custom Cloud Run MCPs because Cloud Run auto-registration does not introspect the MCP server to populate tool schemas in Agent Registry.
   - BigQuery OneMCP (`https://bigquery.googleapis.com/mcp`) is already registered in Agent Registry under `location=global` (`displayName="bigquery.googleapis.com"`) and does not require `services create`.

3. **Dual-Header Cloud Run IAM + Auth Manager 3LO OAuth Pattern (Option 1):**
   - For private Cloud Run MCP servers called from `agent-harness` (`v0.8.2`, `srinandan/agent-harness#110`), `mcpproxy` sends two orthogonal headers:
     - `X-Serverless-Authorization: Bearer <agent OIDC ID token>` (satisfies Cloud Run IAM `--no-allow-unauthenticated` at Google Front End without touching `Authorization`).
     - `Authorization: Bearer <Auth Manager 3LO OBO user token>` (forwarded intact to the MCP container and to BigQuery OneMCP).
   - **Separation of Bindings vs. Direct IAM:**
     - **Agent Registry Bindings** (`gcloud agent-registry bindings create`) enforce `--auth-provider-binding` because they represent delegated/brokered credentials. `portfolio-copilot-agent` uses a single PKCE S256 Google OAuth 2.0 AuthProvider (`portfolio-copilot-google-3lo`) in Agent Identity Auth Manager (`us-central1`) to bind both `portfolio-copilot-agent-mcp` and `portfolio-copilot-agent-bigquery` (`USE_STATIC_MCP=false`).
     - **Direct Cloud Run IAM (no Binding required):** For headless workload-to-MCP calls that rely purely on Agent Identity IAM (such as `portfolio-reviewer-agent` calling `portfolio-copilot-mcp` without interactive browser 3LO consent), Cloud IAM (`roles/run.invoker` + `X-Serverless-Authorization`) is the authorization boundary, configured via deploy-time `STATIC_MCP_CONFIG` (`cloud_run_iam: true`, URL discovered dynamically at deploy time).
   - **Pinning `AGENT_REGISTRY_SOURCE_AGENT_URN`:** Both agent deployments explicitly set `AGENT_REGISTRY_SOURCE_AGENT_URN=urn:agent:projects-${PROJECT_NUMBER}:projects:${PROJECT_NUMBER}:locations:${REGION}:run:services:${SERVICE_NAME}` so Agent Registry binding lookup always resolves the Cloud Run service URN unambiguously.
   - **v1 Auth Manager Callback Redirect URI:** New `gcloud agent-identity auth-providers create` resources assign `https://agentidentitycredentials.googleapis.com/v1/projects/<PROJECT_ID>/locations/<REGION>/authProviders/<PROVIDER_ID>/oauthcallback` (not the legacy `iamconnectorcredentials.../connectors/...` path). This exact URI must be registered on the Google OAuth 2.0 Web Client in GCP Console.
   - **BFF 3LO Continue URI Proxy (`/auth/callback` -> `POST /v1/auth/finalize`):** `portfolio-copilot-agent` sits behind private Cloud Run IAP and binds each session's pending 3LO consent nonce to the caller identity that initiated the A2A turn (`portfolio-copilot-frontend-sa`). Therefore, `portfolio-copilot-google-3lo`'s `defaultContinueUri` points to the browser-accessible frontend BFF (`${FRONTEND_URL}/auth/callback`). On `TASK_STATE_AUTH_REQUIRED`, the BFF caches `{session_id, uid, auth_provider_id, consent_nonce}` server-side; on `GET /auth/callback` it renders a CSRF-protected confirmation page without mutating state; on `POST /auth/callback` it calls `POST ${AGENT_URL}/v1/auth/finalize` authenticated as `portfolio-copilot-frontend-sa` over IAP.

## Consequences

- **Strict read/write isolation:** Neither `portfolio-copilot-agent` nor `portfolio-reviewer-agent` can mutate Firestore records or submit Alpaca orders. All writes and trade executions stay exclusively in the trusted Go BFF (`frontend/server/`).
- **Clean upgrade path to Agent Gateway:** Once Agent Gateway supports Cloud Run backends, `portfolio-copilot-mcp` can be placed behind Agent Gateway with zero changes to agent profiles, skills, or MCP tool schemas.
