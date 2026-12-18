# ADR-0042: Domain-Scoped MCP Servers and Two-Step BigQuery 3LO OBO

- Status: Accepted
- Date: 2026-12-18
- Related issues and PRs: `#466`, `#471`, `#472`, `#474`, `#475`, `#476`, `#478`, `#479`
- Related ADRs: supersedes [ADR-0024](0024-bigquery-mcp-orchestrator.md) and [ADR-0033](0033-bigquery-mcp-parameter-encoding.md); partially supersedes [ADR-0029](0029-bigquery-sql-scoping-and-hardening.md) and [ADR-0035](0035-readonly-mcp-and-oauth-3lo-bindings.md); amends [ADR-0036](0036-two-agent-a2a-streaming-and-go-hitl-gate.md), [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [ADR-0039](0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md), [ADR-0040](0040-byo-alpaca-paper-keys-and-optional-execution.md), and [ADR-0041](0041-agent-harness-v09-structured-outputs.md). See also [ADR-0002](0002-bigquery-plus-firestore-split.md), [ADR-0011](0011-least-privilege-identities.md), [ADR-0034](0034-agent-harness-cloud-run-and-go-core.md), and [ADR-0044](0044-minimal-custom-iam-roles-and-appid-labeling.md).

## Context

Under [ADR-0035](0035-readonly-mcp-and-oauth-3lo-bindings.md) and [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), `portfolio-copilot-agent` paired one custom Go MCP server (`portfolio-copilot-mcp`, 7 tools including `calculate_spending_metrics`) with the first-party BigQuery OneMCP server (`https://bigquery.googleapis.com/mcp`) for checking transaction queries. That layout created four platform and design gaps:

1. No binding-level parameter pinning or scan cap on first-party remote MCP: BigQuery OneMCP (`execute_sql_readonly`) does not let an Agent Registry binding lock `projectId`, `datasetId`, or `tableId`, enforce a server-side `maximumBytesBilled` ceiling, or block routines and UDFs. Spending turns also required multi-step schema discovery round trips (`list_dataset_ids`, `list_table_ids`, `get_table_info`) before running SQL.
2. No resource-scoped OAuth scope: Google OAuth 2.0 grants `https://www.googleapis.com/auth/bigquery.readonly` at project-wide user granularity rather than limiting it to one dataset or table.
3. Mixed blast radius and duplicated aggregation: `calculate_spending_metrics` ran on the Firestore-backed advisory MCP server (which also holds `REVIEWER_SCOPE_HMAC_KEY` for headless Reviewer calls), and MCP tools could not reuse `computeSpendingReportFromBQ` from `frontend/server/handlers.go`.
4. Provisioning order hazard: `scripts/setup_all.sh` ran `setup_bigquery.sh` before `setup_cloudrun.sh` and `setup_mcp_sa.sh`, so service accounts did not exist yet when BigQuery Row Access Policies (RAP) and dataset ACLs ran on a fresh project.

## Decision

**Portfolio Copilot splits read-only MCP traffic into two isolated domain services (`advisory` and `spending`) and gates ad-hoc BigQuery SQL behind a service-account dry run plus end-user 3LO OBO execution.**

### Domain-scoped MCP services and identities

A single static Go binary (`cmd/mcp-server`, `deploy/Dockerfile.mcp`) selects its mode via `--mode=advisory|spending` (defaulting to `MCP_MODE`, then `advisory`) and deploys as two private Cloud Run services.

| Service | Mode | Tools | Service account | Backend access | Auth posture |
|---|---|---|---|---|---|
| `portfolio-copilot-advisory-mcp` | `advisory` | 6 (`get_portfolio_snapshot`, `calculate_portfolio_drift`, `draft_rebalance_action`, `analyze_equity`, `assess_suitability`, `evaluate_ips_rules`) | `portfolio-copilot-advisory-sa` | Firestore viewer-only, SEC EDGAR, Alpaca quotes | 3LO OBO (`openid`, `userinfo.email`) plus BFF-signed `X-Reviewer-Scope-Token` for headless `portfolio-copilot-reviewer-agent` |
| `portfolio-copilot-spending-mcp` | `spending` | 4 (`get_spending_summary`, `get_checking_transactions`, `calculate_spending_metrics`, `query_spending_sql`) | `portfolio-copilot-spending-sa` | BigQuery REST v2 (`portfolio_copilot.checking_transactions`) | Strict interactive 3LO OBO only (`openid`, `userinfo.email`, `bigquery.readonly`); rejects headless IAM and scope tokens (`401`) |

Both services stay under Agent Registry's 10,240-byte `tool-spec` cap (enforced in `scripts/register_mcp.sh` and unit tests). In `spending` mode, `cmd/mcp-server` skips Firestore, SEC EDGAR, and Alpaca initialization; in `advisory` mode, it skips BigQuery initialization. Moving `calculate_spending_metrics` to spending lets both `frontend/server/handlers.go` and `get_spending_summary` call the shared pure helper `finance.SummarizeSpending` in `pkg/finance/spending.go`, keeping `pkg/finance` free of BigQuery imports.

GCP restricts service account IDs to 6 to 30 characters. Because `portfolio-copilot-advisory-mcp-sa` and `portfolio-copilot-spending-mcp-sa` are 33 characters each, both identities drop the `-mcp` infix (`portfolio-copilot-advisory-sa` and `portfolio-copilot-spending-sa`, 29 characters each). `portfolio-copilot-spending-sa` holds zero Firestore roles, zero `REVIEWER_SCOPE_HMAC_KEY` access, and zero BigQuery Row Access Policies.

### Spending tool tiers and isolation model

`portfolio-copilot-spending-mcp` replaces raw BigQuery OneMCP discovery and unrestricted SQL with a three-tier tool contract (registered as `portfolio_copilot_spending_mcp` and attached eagerly alongside `portfolio_copilot_advisory_mcp`):

| Tier | Tools | Purpose and bounds |
|---|---|---|
| **Tier 1 (aggregated)** | `get_spending_summary` | Reads bounded, optionally date-filtered `checking_transactions` rows and returns deterministic totals, average monthly expenses, savings rate, category breakdown, and optional `reserve_months` (using caller-supplied `cash_usd` from `get_portfolio_snapshot`). |
| **Tier 2 (typed lookup)** | `get_checking_transactions`, `calculate_spending_metrics` | Lists transactions with default limit 100, max 500, and explicit `YYYY-MM-DD` bounds; runs pure savings rate, reserve months, and anomaly math. |
| **Tier 3 (gated SQL)** | `query_spending_sql` | Runs a single-statement GoogleSQL `SELECT` against `checking_transactions` only after passing the two-step validation gate (default limit 100, max 500, 10 MB scan cap). |

The two MCP domains deliberately use different backend isolation models. In `advisory` mode (Bundle 1), `portfolio-copilot-advisory-sa` reads Firestore with custom role `portfolio_copilot_advisory_fs` conditioned on `databases/(default)`, and trusted Go code verifies the 3LO bearer token (or BFF-signed reviewer scope token) to bind every read to `caller.Sub` ([ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [ADR-0039](0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md)). In `spending` mode (Bundle 2), the server forwards the verified caller's 3LO bearer token on the request context (not logged, cached, or stored on `Server`, and absent in `advisory` mode) to BigQuery REST v2 so the `user_self_access` RAP (`LOWER(user_email) = LOWER(SESSION_USER())`) enforces isolation natively inside BigQuery.

### Two-step SA dry run and user query

In BigQuery REST v2, `jobs.insert` rejects the `bigquery.readonly` OAuth scope even when `configuration.dryRun` is `true`, requiring the broader `bigquery` or `cloud-platform` scope. By contrast, `jobs.query` and `jobs.getQueryResults` accept `bigquery.readonly`.

To validate ad-hoc SQL without asking users for write-capable `bigquery` scope, `pkg/bigquery.OBOClient` runs two steps for `query_spending_sql`:

1. Step 1 (service-account dry run via `POST /bigquery/v2/projects/{project}/jobs`): calls BigQuery with ADC for `portfolio-copilot-spending-sa` (`dryRun: true`, `useLegacySql: false`, `createSession: false`, pinned `defaultDataset`). Before calling BigQuery, the precheck strips block comments and rejects empty input, SQL over 4 KiB, semicolons, wildcard projections (`SELECT *`, `t.*`, while allowing `COUNT(*)` and arithmetic), restricted columns (`user_id`, `user_email`, `raw_category`), `INFORMATION_SCHEMA`, `WITH RECURSIVE`, `GENERATE_*ARRAY`, `REPEAT`, `CROSS JOIN`, `SYSTEM_TIME`, `APPENDS(`, `CHANGES(`, `AI.*`/`ML.*`, `VECTOR_SEARCH`, `EXTERNAL_OBJECT_TRANSFORM`, and `EXTERNAL_QUERY`.
2. Step 2 (user 3LO query via `POST /bigquery/v2/projects/{project}/queries`): sends `Authorization: Bearer <userBearerToken>` with `maximumBytesBilled` set to 10 MB, `maxResults` set to `limit + 1` (to detect truncation), `timeoutMs: 15000`, `jobTimeoutMs: "30000"`, `createSession: false`, pinned `defaultDataset`, and `labels: {"appid": "portfolio-copilot"}`. If the query does not finish immediately, it polls `jobs.getQueryResults` using the initial pinned `jobId` and `location`, bounded by a 40s deadline, 10 attempts, and exponential backoff under the user token. The client never calls `jobs.insert` with the user token. `executeUserQuery` stays unexported behind `ValidateAndExecuteUserQuery`, which wraps validation errors in `ErrSQLValidation`, checks project IDs and `jobId` format (at most 1,024 characters), and rejects ad-hoc parameter slices.

The dry run fails closed unless every planner invariant holds:

| Dry-run field | Required invariant |
|---|---|
| `statistics.query.statementType` | Must be `SELECT`. |
| `referencedTables` | Must contain exactly one table matching the configured project, dataset, and `checking_transactions`. |
| `referencedRoutines`, `referencedLogicalViews`, `referencedPropertyGraphs` | Must all be empty. |
| `mlStatistics`, `genAiStats`, `externalServiceCosts` | Must all be absent. |
| `statistics.rowLevelSecurityStatistics.rowLevelSecurityApplied` | Must be `true`. |
| `totalBytesProcessed` | When present, must parse between 0 and `MaxBytesBilled` (10 MB). When omitted on RLS-protected dry runs (to avoid row-count side channels), Step 2 still enforces `maximumBytesBilled`. |

`scripts/setup_iam_roles.sh` grants `portfolio-copilot-spending-sa` three minimal custom roles: `portfolio_copilot_bq_job` (project-level), `portfolio_copilot_bq_meta` (dataset-level), and `portfolio_copilot_bq_table_reader` (table-level on `checking_transactions`, bound only after confirming an active RAP excludes the service account). BigQuery requires `bigquery.tables.getData` during dry-run planning; because the service account has no RAP on `checking_transactions`, it reads zero rows. See [ADR-0044](0044-minimal-custom-iam-roles-and-appid-labeling.md) for all seven custom roles and `COPILOT_USERS_GROUP` onboarding.

Both `OBOClient` and `GoogleTokenInfoVerifier` disable HTTP redirects (`http.ErrUseLastResponse`) so bearer tokens cannot leak across redirects, cap response bodies with `io.LimitReader`, sanitize BigQuery HTTP errors (collapsing 4xx statuses during SA dry runs to avoid table-existence oracles), and strip bearer tokens from formatted errors. `toolQuerySpendingSQL` decodes arguments with `DisallowUnknownFields`, rejects restricted result columns, bounds per-cell (1 KiB) and total serialized output (64 KiB), wraps rows with `data_trust: "untrusted"` (stripping control and Unicode bidi-override characters), and logs 16-hex SHA-256 `caller_hash` and `sql_hash` values via `slog` without raw SQL, PII, or tokens. `toolCalculateSpendingMetrics` rejects negative or non-finite inputs, maps overflowed `reserve_months` and `savings_rate` to `null`, and `pkg/bigquery` rejects non-finite floating-point cells.

Fixed tools (`get_spending_summary` and `get_checking_transactions`) skip the dry run and call `QueryUserTransactionsOBO` directly with a hardcoded parameterized `SELECT` query (typed `STRING` `@user_id` plus optional `DATE` `@start_date` and `@end_date`) under the user's 3LO bearer token.

### Bindings and startup invariants

`scripts/setup_copilot_bindings.sh` replaces `BQ_AUTH_PROVIDER` and `${SERVICE_NAME}-bigquery` (BigQuery OneMCP) with `${SERVICE_NAME}-spending`, targeting `portfolio-copilot-spending-mcp` via `SPENDING_AUTH_PROVIDER` (defaulting to `MCP_AUTH_PROVIDER`) with scopes `openid,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/bigquery.readonly`.

In cross-organization deployments, where the GCP project belongs to a different organization than the user's Google Workspace account, Workspace App Access Control can allow sign-in scopes (`openid`, `userinfo.email`) on an external OAuth client while blocking `bigquery.readonly` with `Error 400: access_not_configured`. Separating `SPENDING_AUTH_PROVIDER` lets operators back spending consent with an Internal OAuth 2.0 Web Client in the user's Workspace organization and pin it via `SPENDING_OBO_ALLOWED_CLIENT_IDS` on `portfolio-copilot-spending-mcp`. Because BigQuery `jobs.query` is resource-based, billing and quota remain on the dataset's GCP project.

Three additional wiring invariants apply:

1. `portfolio-copilot-agent` retains `roles/mcp.toolUser` because the `agentregistry` MCP server still requires it.
2. When running on Cloud Run (`K_SERVICE` is set) in `spending` mode, `cmd/mcp-server` refuses to start unless `ENFORCE_OBO_AUTH` is `true`, `ALLOW_HEADLESS_IAM_CALLERS` is not `true`, and `OBO_REQUIRED_SCOPES` includes `bigquery.readonly`.
3. `scripts/setup_all.sh` runs `setup_cloudrun.sh`, `setup_mcp_sa.sh`, and `setup_secrets.sh` before `setup_bigquery.sh`, and `setup_bigquery.sh` invokes `setup_mcp_sa.sh --grant-dataset-only` so dataset-level `portfolio_copilot_bq_meta` applies regardless of invocation order.

## Alternatives considered

| Option | Why we rejected it |
|---|---|
| **Keep 1P BigQuery OneMCP directly** | Cannot lock `projectId`, `datasetId`, `tableId`, or `maximumBytesBilled` on the Agent Registry binding, cannot block routines, wildcards, or time travel server-side, and forces multi-step schema discovery round trips on each turn. |
| **Service-account-only BigQuery queries** | Requires granting `portfolio-copilot-spending-sa` a RAP to read all users' rows and leaves application code as the sole isolation boundary for ad-hoc SQL. Keeping 3LO OBO enforces isolation natively inside BigQuery via `SESSION_USER()` RLS and preserves end-user Cloud Audit Log attribution. |
| **Request write-capable `bigquery` scope for user dry runs** | Over-privileges the delegated user token on each spending turn, expanding RCE blast radius to BigQuery writes. Pairing SA dry runs with user `jobs.query` keeps end-user consent read-only. |
| **Single monolithic MCP server** | Mixes Firestore IAM, BigQuery IAM, and `REVIEWER_SCOPE_HMAC_KEY` onto one service account and pushes the combined tool schema closer to Agent Registry's 10,240-byte `tool-spec` cap. |
| **Database-per-user in Firestore** | Hits per-project named database quotas, multiplies index and backup lifecycle overhead, and creates per-user IAM policy churn on signup. |

## Security caveats and 1P gap signals

Because Google OAuth's `bigquery.readonly` scope is not restricted to one dataset or table, an attacker who achieves remote code execution inside `portfolio-copilot-spending-mcp` could replay an in-flight user bearer token against any BigQuery resource that user can read. Mitigations are a distroless nonroot runtime image without a shell (`deploy/Dockerfile.mcp`), strictly request-scoped bearer tokens, redirect refusal, dry-run validation before executing user SQL, `OBO_ALLOWED_CLIENT_IDS` pinning, no headless or reviewer access, and zero Firestore or secret credentials on `portfolio-copilot-spending-sa`.

The `user_self_access` RAP filters on `LOWER(user_email) = LOWER(SESSION_USER())`. Users must still hold BigQuery IAM permission to query the project and table, and the stamped `user_email` from IAP ingestion must match the Google OAuth identity's `SESSION_USER()`. External or cross-org accounts remain governed by project IAM and OAuth client audience restrictions.

The custom `portfolio-copilot-spending-mcp` facade is a concrete feedback record for managed 1P remote MCP (such as BigQuery OneMCP) and Agent Registry Bindings:

1. Binding-level parameter pinning: lock `projectId`, `datasetId`, and `tableId` on a binding without relying on LLM prompt discipline.
2. Binding-level cost guardrails: enforce `maximumBytesBilled` and row limits server-side per binding.
3. Resource-scoped OAuth tokens: issue dataset- or table-scoped read-only OAuth credentials so a compromised MCP server cannot query unrelated user-accessible tables.
4. Cohesive domain tools: expose pre-aggregated Tier 1 and Tier 2 tools to eliminate multi-step schema discovery round trips and keep deterministic math outside LLM arithmetic.

## Consequences and migration checklist

- `portfolio-copilot-agent` gets single-call deterministic spending summaries and bounded transaction listings while keeping ad-hoc SQL behind a fail-closed planner gate and native BigQuery RLS.
- `portfolio-copilot-reviewer-agent` (renamed from `portfolio-reviewer-agent` in `#471`) has zero network IAM (`roles/run.invoker`), zero binding, and zero code path into `portfolio-copilot-spending-mcp` or BigQuery.
- Public Dockerfile base images are pinned to multi-arch `@sha256:` digests, `MCP_URL` build arguments in `deploy/Dockerfile.{copilot,reviewer}` accept `https://` only, and `frontend/cloudbuild.yaml` sets `requestedVerifyOption: VERIFIED` (`#478`).
- `scripts/deploy_mcp.sh` and `deploy/cloudbuild.mcp.yaml` enforce `OBO_ALLOWED_CLIENT_IDS`, concurrency of 10, and `--clear-secrets` (no secret mounts in spending mode).

When upgrading an existing deployment, delete three sets of superseded legacy resources once traffic moves to the new services:

1. Legacy Agent Registry bindings (`portfolio-copilot-agent-bigquery` and `portfolio-copilot-agent-mcp` in `${REGION}`).
2. Legacy `portfolio-copilot-mcp` Cloud Run service, Agent Registry service entry, Artifact Registry package, and `portfolio-copilot-mcp-sa`.
3. Legacy `portfolio-reviewer-agent` Cloud Run service, Artifact Registry package, and superseded SPIFFE Agent Identity IAM bindings.
