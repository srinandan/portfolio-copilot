# ADR-0035: Read-Only Go MCP Server and OAuth 3LO Bindings

## Status

Accepted. Partially superseded by [ADR-0039](0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md), [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md) (splitting `portfolio-copilot-mcp` into `portfolio-copilot-advisory-mcp` and `portfolio-copilot-spending-mcp`, removing BigQuery OneMCP), and [ADR-0044](0044-minimal-custom-iam-roles-and-appid-labeling.md) (custom IAM roles). Supersedes [ADR-0023](0023-firestore-mcp-orchestrator.md). Extends [ADR-0011](0011-least-privilege-identities.md) and [ADR-0024](0024-bigquery-mcp-orchestrator.md).

## Context

After moving from the Python orchestrator to Cloud Run agents (ADR-0034), the agents required governed, deterministic read access to Firestore portfolio state (`pkg/finance`, `pkg/market`) and BigQuery checking transactions.

Granting an agent Firestore write permissions or Alpaca brokerage secrets breaks least privilege and allows prompt injection to bypass HITL trade governance. Because Agent Gateway for Cloud Run is not yet available, MCP transport and authentication rely on Cloud IAM, Agent Registry, and Agent Identity Auth Manager.

## Decision

1. **Read-only Go Cloud Run MCP server:** Implement `portfolio-copilot-mcp` in `pkg/mcpserver/` and `cmd/mcp-server/` using `modelcontextprotocol/go-sdk` (Streamable HTTP at `/mcp`). Expose 7 read-only tools with flat JSON Schemas (~3.4 KB total, within Agent Registry's 10 KB cap): `get_portfolio_snapshot`, `calculate_portfolio_drift`, `draft_rebalance_action`, `analyze_equity`, `assess_suitability`, `calculate_spending_metrics`, and `evaluate_ips_rules`. Run the service under dedicated `portfolio-copilot-mcp-sa` (`roles/datastore.viewer` and `roles/cloudtrace.agent` only) with `--no-allow-unauthenticated`.
2. **Explicit Agent Registry tool-spec registration:** Register `portfolio-copilot-mcp` through `scripts/register_mcp.sh` using `gcloud agent-registry services create --mcp-server-spec-type=tool-spec` populated from `go run ./cmd/mcp-server --print-tool-spec`. Do not use Cloud Run auto-ingestion (`--functional-type=MCP_SERVER`) because it does not introspect custom MCP tool schemas. BigQuery OneMCP (`https://bigquery.googleapis.com/mcp`) is already present in Agent Registry (`location=global`).
3. **Dual-header Cloud Run IAM and Auth Manager 3LO OAuth:** For private Cloud Run MCP servers, `mcpproxy` attaches two independent headers:
   - `X-Serverless-Authorization: Bearer <agent OIDC ID token>` to satisfy Cloud Run IAM at Google Front End.
   - `Authorization: Bearer <Auth Manager 3LO user token>` forwarded to the MCP container.
4. **Bindings versus direct IAM:**
   - **Agent Registry Bindings:** `portfolio-copilot-agent` uses a PKCE S256 Google OAuth 2.0 AuthProvider (`portfolio-copilot-google-3lo`) in `us-central1` with canonical Google OAuth scopes (`openid,https://www.googleapis.com/auth/userinfo.email`) so Auth Manager's granted-scope check matches Google OAuth's token response. BigQuery OneMCP binding is optional (`BQ_AUTH_PROVIDER`) for organizations that permit BigQuery OAuth scopes.
   - **Direct Cloud Run IAM:** `portfolio-reviewer-agent` runs headless without interactive browser consent, so it calls `portfolio-copilot-mcp` through Cloud Run IAM (`roles/run.invoker` plus `X-Serverless-Authorization`) configured via deploy-time `STATIC_MCP_CONFIG`.
   - **Pinned source agent URN:** Both agent services set `AGENT_REGISTRY_SOURCE_AGENT_URN` to their Cloud Run service URN so binding resolution stays unambiguous.
   - **Auth Manager callback and BFF continue URI:** Register the v1 Auth Manager redirect URI (`https://agentidentitycredentials.googleapis.com/v1/projects/<PROJECT_ID>/locations/<REGION>/authProviders/<PROVIDER_ID>/oauthcallback`) on the Google OAuth 2.0 Web Client. Point `defaultContinueUri` to `${FRONTEND_URL}/auth/callback`: `frontend/server/auth_callback.go` renders a CSRF-protected confirmation form on `GET`, calls `POST ${AGENT_URL}/v1/auth/finalize` as `portfolio-copilot-frontend-sa` over IAP on `POST`, and redirects (`303`) to `/?auth_finalized=1` so the UI resumes the user's prompt automatically.

## Consequences

- **Read/write isolation:** Neither agent service can write to the `(default)` Firestore database (holdings, IPS, pending actions, audit logs) or submit Alpaca orders. All portfolio state mutations and trade submissions remain in `frontend/server/`. When opt-in sandbox workspace persistence is enabled on `portfolio-copilot-agent`, writes are isolated to a separate named Firestore database (`agent-workspaces`) enforced by a Cloud IAM database-level condition (`resource.name=='projects/<PROJECT_ID>/databases/agent-workspaces'`).
- **Upgrade path to Agent Gateway:** When Agent Gateway supports Cloud Run backends, `portfolio-copilot-mcp` can move behind Agent Gateway without changing agent profiles, skills, or tool schemas.
