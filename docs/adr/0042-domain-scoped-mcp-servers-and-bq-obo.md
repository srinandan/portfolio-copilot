# ADR-0042: Domain-Scoped MCP Servers and Two-Step BigQuery 3LO OBO

- **Status:** Accepted
- **Date:** 2026-12-18
- **Related Issues / PRs:** `#466`, `#471`, `#472`, `#474`, `#475`, `#476`, `#478`, `#479`
- **Related ADRs:** Supersedes [ADR-0024](0024-bigquery-mcp-orchestrator.md) and [ADR-0033](0033-bigquery-mcp-parameter-encoding.md); partially supersedes [ADR-0029](0029-bigquery-sql-scoping-and-hardening.md) and [ADR-0035](0035-readonly-mcp-and-oauth-3lo-bindings.md); amends [ADR-0036](0036-two-agent-a2a-streaming-and-go-hitl-gate.md), [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [ADR-0039](0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md), [ADR-0040](0040-byo-alpaca-paper-keys-and-optional-execution.md), and [ADR-0041](0041-agent-harness-v09-structured-outputs.md). See also [ADR-0002](0002-bigquery-plus-firestore-split.md), [ADR-0011](0011-least-privilege-identities.md), [ADR-0034](0034-agent-harness-cloud-run-and-go-core.md), and [ADR-0044](0044-minimal-custom-iam-roles-and-appid-labeling.md).

## Context

Under [ADR-0035](0035-readonly-mcp-and-oauth-3lo-bindings.md) and [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), `portfolio-copilot-agent` paired a single custom Go MCP server (`portfolio-copilot-mcp`, exposing 7 tools including `calculate_spending_metrics`) with the first-party BigQuery OneMCP server (`https://bigquery.googleapis.com/mcp`) for checking transaction queries.

That layout exposed four platform and design gaps:

1. **No binding-level parameter pinning or scan cap on 1P remote MCP:** BigQuery OneMCP (`execute_sql_readonly`) does not let an Agent Registry binding lock `projectId`, `datasetId`, or `tableId`, nor enforce a server-side `maximumBytesBilled` ceiling or routine/UDFs denylist. Every spending turn also paid multi-step schema-discovery round trips (`list_dataset_ids`, `list_table_ids`, `get_table_info`) before running SQL.
2. **No resource-scoped OAuth scope:** Google OAuth 2.0 offers `https://www.googleapis.com/auth/bigquery.readonly` at project-wide user granularity rather than scoped to one dataset or table.
3. **Mixed blast radius and duplicated aggregation:** `calculate_spending_metrics` lived on the Firestore-backed advisory MCP server (which also holds `REVIEWER_SCOPE_HMAC_KEY` for headless Reviewer calls), and spending aggregation logic in `frontend/server/handlers.go` (`computeSpendingReportFromBQ`) could not be reused by MCP tools.
4. **Provisioning order hazard in `scripts/setup_all.sh`:** `setup_bigquery.sh` ran before `setup_cloudrun.sh` and `setup_mcp_sa.sh`, so service accounts did not yet exist when BigQuery Row Access Policies and dataset ACLs were applied on a fresh project.

## Decision

### 1. Split into two domain-scoped MCP servers from one dual-mode Go binary

Keep a single static Go binary (`cmd/mcp-server`, `deploy/Dockerfile.mcp`) selected via `--mode=advisory|spending` (defaulting to `MCP_MODE`, then `advisory`) and deploy it as two isolated private Cloud Run services:

| Service | Mode | Tool count | Service account | Backend access | Auth posture |
|---|---|---|---|---|---|
| `portfolio-copilot-advisory-mcp` | `advisory` | 6 (`get_portfolio_snapshot`, `calculate_portfolio_drift`, `draft_rebalance_action`, `analyze_equity`, `assess_suitability`, `evaluate_ips_rules`) | `portfolio-copilot-advisory-sa` | Firestore viewer-only, SEC EDGAR, Alpaca quotes | 3LO OBO (`openid`, `userinfo.email`) plus BFF-signed `X-Reviewer-Scope-Token` for headless `portfolio-copilot-reviewer-agent` |
| `portfolio-copilot-spending-mcp` | `spending` | 4 (`get_spending_summary`, `get_checking_transactions`, `calculate_spending_metrics`, `query_spending_sql`) | `portfolio-copilot-spending-sa` | BigQuery REST v2 (`portfolio_copilot.checking_transactions`) | Strict interactive 3LO OBO only (`openid`, `userinfo.email`, `bigquery.readonly`); headless IAM and scope tokens rejected fail-closed (`401`) |

Both services stay under Agent Registry's 10,240-byte `tool-spec` cap (enforced in `scripts/register_mcp.sh` and unit tests). `cmd/mcp-server` skips Firestore, SEC EDGAR, and Alpaca initialization in `spending` mode, and skips BigQuery initialization in `advisory` mode. `calculate_spending_metrics` moves from advisory to spending, and both `frontend/server/handlers.go` and `get_spending_summary` delegate to the shared pure helper `finance.SummarizeSpending` in `pkg/finance/spending.go` (preserving `pkg/finance` depguard isolation).

### 2. Service account naming and GCP's 30-character ID limit

GCP restricts service account IDs to 6–30 characters. `portfolio-copilot-advisory-mcp-sa` (33 chars) and `portfolio-copilot-spending-mcp-sa` (33 chars) exceed the limit. Both identities drop the `-mcp` infix:

- `portfolio-copilot-advisory-sa` (29 chars)
- `portfolio-copilot-spending-sa` (29 chars)

`portfolio-copilot-spending-sa` holds zero Firestore roles, zero `REVIEWER_SCOPE_HMAC_KEY` Secret Manager access, and zero BigQuery Row Access Policies.

### 3. Tier 1–3 MCP tool ladder for spending

Replace raw BigQuery OneMCP discovery and ad-hoc SQL with a three-tier tool contract on `portfolio-copilot-spending-mcp` (registered as `portfolio_copilot_spending_mcp` and attached eagerly alongside `portfolio_copilot_advisory_mcp`):

- **Tier 1 (domain-aggregated):** `get_spending_summary` — fetches bounded, optionally date-filtered `checking_transactions` rows and returns deterministic totals, average monthly expenses, savings rate, category breakdown, and optional `reserve_months` (when the caller supplies `cash_usd` from `get_portfolio_snapshot`).
- **Tier 2 (typed bounded lookup and pure math):** `get_checking_transactions` (default limit 100, max 500, explicit `YYYY-MM-DD` bounds) and `calculate_spending_metrics` (pure savings rate, reserve months, and anomaly check).
- **Tier 3 (gated escape hatch):** `query_spending_sql` — executes a single-statement GoogleSQL `SELECT` against `checking_transactions` only after passing the two-step validation gate below (default limit 100, max 500, 10 MB scan cap).

### 4. Bundle 1 (Firestore SA) vs Bundle 2 (BigQuery 3LO OBO + RLS)

- **Bundle 1 (advisory / Firestore):** Uses `portfolio-copilot-advisory-sa` (custom role `portfolio_copilot_advisory_fs` conditioned on `databases/(default)`) and enforces per-user isolation in trusted Go by verifying the 3LO bearer token (or BFF-signed reviewer scope token) and binding every read to `caller.Sub` ([ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [ADR-0039](0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md)). Database-per-user in Firestore was rejected because it creates operational sprawl, runs into per-project named database quotas, multiplies index and backup lifecycle management, and requires per-user IAM policy churn on signup.
- **Bundle 2 (spending / BigQuery):** Forwards the verified caller's 3LO bearer token on the request context (never logged, cached, or stored on `Server`, and never populated in `advisory` mode) to BigQuery REST v2 so `user_self_access` Row Access Policies (`LOWER(user_email) = LOWER(SESSION_USER())`) enforce isolation natively inside BigQuery.

### 5. Two-step SA `dryRun` plus user `jobs.query`

In BigQuery REST v2, `jobs.insert` rejects the `bigquery.readonly` OAuth scope even when `configuration.dryRun` is `true` (it requires the broader `bigquery` or `cloud-platform` scope). By contrast, `jobs.query` and `jobs.getQueryResults` accept `bigquery.readonly`.

To validate ad-hoc SQL without asking end users for write-capable `bigquery` scope, `pkg/bigquery.OBOClient` runs two steps for `query_spending_sql`:

1. **Step 1 — Service-account `dryRun` (`POST /bigquery/v2/projects/{project}/jobs`):** Uses ADC for `portfolio-copilot-spending-sa` with `dryRun: true`, `useLegacySql: false`, `createSession: false`, and pinned `defaultDataset`. Rejects empty input, SQL exceeding 4 KiB, `;`, wildcard projections (`SELECT *`, `t.*`, preserving `COUNT(*)` and arithmetic), restricted columns (`user_id`, `user_email`, `raw_category`), `INFORMATION_SCHEMA`, `WITH RECURSIVE`, `GENERATE_*ARRAY`, `REPEAT`, `CROSS JOIN`, `SYSTEM_TIME`, `APPENDS(`, `CHANGES(`, `AI.*`/`ML.*`, `VECTOR_SEARCH`, `EXTERNAL_OBJECT_TRANSFORM`, and `EXTERNAL_QUERY` (after stripping block comments) before calling BigQuery. Fails closed unless `statistics.query.statementType == "SELECT"`, `len(referencedRoutines) == 0`, `len(referencedLogicalViews) == 0`, `len(referencedPropertyGraphs) == 0`, `mlStatistics`/`genAiStats`/`externalServiceCosts` are absent, `len(referencedTables) == 1` matching `{projectID, dataset, "checking_transactions"}`, and `statistics.rowLevelSecurityStatistics.rowLevelSecurityApplied == true`. When `totalBytesProcessed` is present, it must parse cleanly as `0 <= n <= MaxBytesBilled` (10 MB); BigQuery omits `totalBytesProcessed` on RLS-protected `dryRun` jobs to avoid leaking row-count side channels, so omitted values are permitted while `jobs.query` still enforces `maximumBytesBilled`.
   - `scripts/setup_iam_roles.sh` provisions minimal GA custom roles for `portfolio-copilot-spending-sa`: `portfolio_copilot_bq_job` (`bigquery.jobs.create`, project-level), `portfolio_copilot_bq_meta` (`bigquery.datasets.get`, dataset-level), and `portfolio_copilot_bq_table_reader` (`bigquery.tables.get`, `bigquery.tables.getData`, bound strictly at the table level on `checking_transactions` after verifying at least one active Row Access Policy excludes `portfolio-copilot-spending-sa`). BigQuery checks `bigquery.tables.getData` during `dryRun` planning; because `portfolio-copilot-spending-sa` has **no** Row Access Policy on `checking_transactions`, it can read zero rows even with that permission. (See [ADR-0044](0044-minimal-custom-iam-roles-and-appid-labeling.md) for all seven custom IAM roles and `COPILOT_USERS_GROUP` onboarding.)
2. **Step 2 — User 3LO `jobs.query` (`POST /bigquery/v2/projects/{project}/queries`):** Authenticates with `Authorization: Bearer <userBearerToken>`, sets `maximumBytesBilled` (10 MB), `maxResults = limit + 1` (to detect `truncated`), `timeoutMs: 15000`, `jobTimeoutMs: "30000"`, `createSession: false`, pinned `defaultDataset`, and `labels: {"appid": "portfolio-copilot"}`. If `jobComplete` is `false`, polls `GET /projects/{project}/queries/{jobId}` (`jobs.getQueryResults`, passing the initial pinned `jobId` and `location`, bounded by a 40s deadline, 10-attempt cap, and exponential backoff) under the user token. Never calls `jobs.insert` with the user token. `executeUserQuery` stays unexported behind `ValidateAndExecuteUserQuery`, which wraps validation errors in `ErrSQLValidation`, validates project IDs and `jobId` format/length (`<= 1024`), and rejects ad-hoc parameter slices.

Both `OBOClient` and `GoogleTokenInfoVerifier` configure `http.Client.CheckRedirect` to return `http.ErrUseLastResponse` so bearer tokens cannot leak across redirects, cap response body reads with `io.LimitReader`, sanitize BigQuery HTTP errors (collapsing 4xx statuses during SA `dryRun` to avoid table/column existence oracles), and strip bearer tokens from formatted HTTP errors. `toolQuerySpendingSQL` also decodes arguments with `DisallowUnknownFields`, rejects restricted result columns, bounds per-cell (1 KiB) and total serialized output (64 KiB), frames returned rows with `data_trust: "untrusted"` (stripping control and Unicode bidi-override characters), and emits structured `slog` audit logs containing 16-hex SHA-256 `caller_hash` and `sql_hash` values (never raw SQL, PII, or tokens). `toolCalculateSpendingMetrics` rejects negative or non-finite inputs, maps overflowed `reserve_months` / `savings_rate` to `null`, and `pkg/bigquery` rejects non-finite `FLOAT`/`FLOAT64` cells.

Fixed tools (`get_spending_summary`, `get_checking_transactions`) skip `dryRun` and invoke `QueryUserTransactionsOBO` directly with a hardcoded parameterized `SELECT ... FROM checking_transactions WHERE user_id = @user_id` query (plus optional typed `DATE` bounds `@start_date` and `@end_date`) executed under the user's 3LO bearer token.

### 6. Agent Registry bindings and startup invariants

- `scripts/setup_copilot_bindings.sh` replaces `BQ_AUTH_PROVIDER` and `${SERVICE_NAME}-bigquery` (BigQuery OneMCP) with `${SERVICE_NAME}-spending`, targeting `portfolio-copilot-spending-mcp` and using `SPENDING_AUTH_PROVIDER` (defaulting to `MCP_AUTH_PROVIDER`) with scopes `openid,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/bigquery.readonly`.
  - **Why `SPENDING_AUTH_PROVIDER` can differ from `MCP_AUTH_PROVIDER`:** In cross-organization deployments (where the GCP project belongs to a different organization than the user's Google Workspace account), Workspace App Access Control may permit sign-in scopes (`openid`, `userinfo.email`) on an external OAuth client while blocking `bigquery.readonly` with `Error 400: access_not_configured`. Separating `SPENDING_AUTH_PROVIDER` lets operators back spending consent with an **Internal** OAuth 2.0 Web Client created in the user's Workspace organization and pin it via `SPENDING_OBO_ALLOWED_CLIENT_IDS` on `portfolio-copilot-spending-mcp`. Because BigQuery `jobs.query` is resource-based, billing and quota remain on the dataset's GCP project.
- `roles/mcp.toolUser` remains on `portfolio-copilot-agent` because it is still required for the `agentregistry` MCP server.
- `cmd/mcp-server` refuses to start on Cloud Run (`K_SERVICE != ""`) in `spending` mode if `ENFORCE_OBO_AUTH != "true"`, if `ALLOW_HEADLESS_IAM_CALLERS == "true"`, or if a custom `OBO_REQUIRED_SCOPES` omits `bigquery.readonly`.
- `scripts/setup_all.sh` runs `setup_cloudrun.sh`, `setup_mcp_sa.sh`, and `setup_secrets.sh` before `setup_bigquery.sh`, and `setup_bigquery.sh` invokes `setup_mcp_sa.sh --grant-dataset-only` so dataset-level `portfolio_copilot_bq_meta` is applied regardless of invocation order.

## Alternatives considered

| Option | Why it was rejected |
|---|---|
| **Keep 1P BigQuery OneMCP directly** | Cannot lock `projectId`/`datasetId`/`tableId` or `maximumBytesBilled` on the Agent Registry binding, cannot block routines/wildcards/time-travel server-side, and forces multi-step schema discovery round trips on every turn. |
| **Service-account-only BigQuery queries (`WHERE user_id = @user_id`)** | Requires granting `portfolio-copilot-spending-sa` a Row Access Policy to read all users' rows and makes application code the sole isolation boundary for ad-hoc SQL. Keeping 3LO OBO enforces isolation natively inside BigQuery via `SESSION_USER()` RLS and preserves end-user Cloud Audit Log attribution. |
| **Request write-capable `bigquery` scope so the user token runs `jobs.insert` `dryRun`** | Over-privileges the delegated user token on every spending turn (amplifying the RCE blast radius to BigQuery writes). Pairing SA `dryRun` with user `jobs.query` keeps end-user consent strictly `bigquery.readonly`. |
| **Single monolithic MCP server** | Mixes Firestore IAM, BigQuery IAM, and `REVIEWER_SCOPE_HMAC_KEY` onto one service account and pushes the combined tool schema closer to Agent Registry's 10,240-byte `tool-spec` cap. |
| **Database-per-user in Firestore (to mirror BigQuery OBO isolation)** | Triggers per-project named database limits, multiplies index and backup lifecycle overhead, and creates per-user IAM policy churn on signup. |

## Security caveats and boundaries

- **RCE caveat on non-resource-scoped `bigquery.readonly`:** Because Google OAuth's `bigquery.readonly` scope is not restricted to a single dataset or table, an attacker who achieves remote code execution inside `portfolio-copilot-spending-mcp` could replay an in-flight user bearer token against any BigQuery resource that user can read. Mitigations: distroless nonroot runtime image with no shell (`deploy/Dockerfile.mcp`), strictly request-scoped bearer tokens (never cached, logged, or stored on `Server`), redirect refusal (`http.ErrUseLastResponse`), strict `dryRun` validation before executing user SQL, `OBO_ALLOWED_CLIENT_IDS` pinning, no headless/reviewer access, and zero Firestore or secret credentials on `portfolio-copilot-spending-sa`.
- **Same-org RLS scope:** The `user_self_access` Row Access Policy filters on `LOWER(user_email) = LOWER(SESSION_USER())`. Users must still hold BigQuery IAM permission to query the project/dataset (typically within the same organization), and the stamped `user_email` from IAP ingestion must match the Google OAuth identity's `SESSION_USER()`. External or cross-org accounts remain governed by project IAM and OAuth client audience restrictions.

## 1P remote MCP gap signals

The custom `portfolio-copilot-spending-mcp` facade serves as a concrete feedback record for managed 1P remote MCP (such as BigQuery OneMCP) and Agent Registry Bindings:

1. **Binding-level parameter pinning:** Ability to lock `projectId`, `datasetId`, and `tableId` on a binding without relying on LLM prompt discipline.
2. **Binding-level cost guardrails:** Ability to enforce `maximumBytesBilled` and row limits server-side per binding.
3. **Resource-scoped OAuth tokens:** Dataset- or table-scoped read-only OAuth credentials so a compromised MCP server cannot query unrelated user-accessible BigQuery tables.
4. **Cohesive domain tools:** Pre-aggregated Tier 1/Tier 2 tools eliminate multi-step schema discovery round trips and keep deterministic math outside LLM arithmetic.

## Consequences and migration checklist

- `portfolio-copilot-agent` gets single-call deterministic spending summaries and bounded transaction listings while preserving ad-hoc SQL flexibility behind a fail-closed AST/planner gate and native BigQuery RLS.
- `portfolio-copilot-reviewer-agent` (renamed from `portfolio-reviewer-agent` in `#471`) has zero network IAM (`roles/run.invoker`), zero binding, and zero code path into `portfolio-copilot-spending-mcp` or BigQuery.
- Public Dockerfile base images are pinned to multi-arch `@sha256:` digests, `MCP_URL` build arguments in `deploy/Dockerfile.{copilot,reviewer}` accept `https://` only, and `frontend/cloudbuild.yaml` sets `requestedVerifyOption: VERIFIED` (`#478`).
- `scripts/deploy_mcp.sh` and `deploy/cloudbuild.mcp.yaml` enforce `OBO_ALLOWED_CLIENT_IDS`, `--concurrency=10`, and `--clear-secrets` (no secret mounts in spending mode).
- **Upgrading existing deployments (remove superseded legacy resources):**
  1. Delete the legacy Agent Registry bindings (`portfolio-copilot-agent-bigquery` and `portfolio-copilot-agent-mcp` in `${REGION}`).
  2. Delete the legacy `portfolio-copilot-mcp` Cloud Run service, its Agent Registry service entry, its Artifact Registry package, and `portfolio-copilot-mcp-sa` once all traffic and bindings point to `portfolio-copilot-advisory-mcp` and `portfolio-copilot-advisory-sa`.
  3. Delete the legacy `portfolio-reviewer-agent` Cloud Run service, its Artifact Registry package, and its superseded SPIFFE Agent Identity IAM bindings once traffic routes to `portfolio-copilot-reviewer-agent`.
