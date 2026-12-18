# ADR-0038: End-to-End Per-User IAP Isolation, 3LO OBO MCP Enforcement, BigQuery RLS, and SA-Owned Fixtures

## Status

Accepted. Amended by [ADR-0039](0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md) (scoped headless reviewer tokens), [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md) (replacing BigQuery OneMCP with `portfolio-copilot-spending-mcp` and splitting `advisory` MCP), and [ADR-0043](0043-multi-user-standalone-gchat-3lo-obo.md) (multi-user Google Chat `sa_jwt` assertions). Extends [ADR-0011](0011-least-privilege-identities.md), [ADR-0013](0013-authenticated-cloud-run.md), [ADR-0031](0031-storage-identity-and-cache-isolation.md), [ADR-0035](0035-readonly-mcp-and-oauth-3lo-bindings.md), [ADR-0036](0036-two-agent-a2a-streaming-and-go-hitl-gate.md), and [ADR-0037](0037-copilot-first-chat-workspace-and-iap-identity.md).

## Context

Previously, Native Cloud Run IAP protected `portfolio-copilot-frontend` only as a perimeter login gate, not as a tenant isolation boundary:

1. Every Go BFF handler read `user_id` from client query parameters or request bodies defaulting to `"demo_user"`, and returned synthetic `defaultHoldings()` / `defaultUserProfile()` ("Alex Mercer") when Firestore returned `NotFound`.
2. `portfolio-copilot-mcp` accepted whatever `user_id` tool argument the LLM passed without verifying it against the incoming 3LO OAuth bearer token.
3. BigQuery `checking_transactions` lacked a `user_email` column and Row-Level Access Policies (`SESSION_USER()`), so tenant scoping depended solely on SQL `WHERE` clauses.
4. `scripts/load_test_data.sh` seeded sample fixtures under `"demo_user"` using `WRITE_TRUNCATE`, meaning every authenticated human user saw shared demo records and re-running the loader could overwrite uploaded transactions.

## Decision

1. **Authoritative IAP caller identity in the Go BFF (`frontend/server/auth.go`):**
   - Add `IAPIdentityMiddleware` mounted across `/api/*` and configure `REQUIRE_IAP=true` on Cloud Run (`frontend/cloudbuild.yaml`).
   - Extract the caller's Google subject (`sub`) and email from `X-Goog-Authenticated-User-ID`, `X-Goog-Authenticated-User-Email`, and `X-Goog-IAP-JWT-Assertion` (supporting optional cryptographic JWT verification via `IAP_JWT_AUDIENCE`), and fail closed (`401 Unauthorized`) when `REQUIRE_IAP=true` and identity is missing.
   - Derive the canonical ADR-0031-safe `user_id` from Google's immutable numeric `sub` (which matches both Cloud Run IAP and Google OAuth 2.0 3LO `userinfo`), and ignore client-supplied `user_id` across every `/api/*` route.
   - Stamp `action.UserID` when staging `ProposedAction` in Firestore and enforce `action.UserID == caller.UserID` on `POST /api/plan/resume` (`frontend/server/hitl.go`).
   - Namespace uploaded IPS document IDs per user (`ips_<user_id>`) so multiple users uploading the same sample `ips.json` never collide in Firestore.
2. **Honest empty states and GitHub sample data links (no built-in seed button):**
   - Remove `store.IsNotFound` fallbacks to fake `defaultHoldings()` / `defaultUserProfile()` / `defaultDocuments()` whenever Firestore is connected; compute live drift (`finance.CalculateDrift`) and live spending reports from the caller's own Firestore/BigQuery records when precomputed report docs do not exist.
   - Surface direct links to the canonical raw sample fixtures in GitHub (`testdata/holdings.json`, `ips.json`, `liabilities.json`, `checking_transactions.csv`) on `/documents` and empty dashboard states so each user can download and upload sample files scoped strictly to their own account.
3. **Defense-in-depth 3LO OBO enforcement in `portfolio-copilot-mcp` (`pkg/mcpserver/auth.go`):**
   - Deploy `portfolio-copilot-mcp` with `ENFORCE_OBO_AUTH=true` and `ALLOW_HEADLESS_IAM_CALLERS=true`.
   - On `tools/call`, validate any incoming `Authorization: Bearer <token>` against Google's OIDC `userinfo` endpoint (cached for 5 minutes keyed by SHA-256 of the token; raw tokens are never stored), default omitted `user_id` to `caller.Sub`, and fail closed on invalid tokens (`401`) or cross-tenant `user_id` mismatches (`access denied`).
   - Permit headless `portfolio-reviewer-agent` Cloud Run IAM calls (which carry no user 3LO `Authorization` header) strictly because `--no-allow-unauthenticated` restricts ingress to the two authorized agent principals and `portfolio-copilot-agent` is bound through Auth Manager 3LO.
4. **BigQuery `user_email`, Row-Level Access Policies, and SA-owned test fixtures:**
   - Add a `user_email` STRING column to `portfolio_copilot.checking_transactions` (`pkg/bigquery.TransactionRecord`, `scripts/setup_bigquery.sh`), stamped from the caller's verified email on CSV upload.
   - Apply BigQuery Row-Level Access Policies on `checking_transactions`:
     - `user_self_access`: `GRANT TO ("allAuthenticatedUsers") FILTER USING (LOWER(user_email) = LOWER(SESSION_USER()))` — enforces native database-level isolation for BigQuery OneMCP 3LO OBO calls.
     - `bff_service_account_access`: `GRANT TO ("serviceAccount:portfolio-copilot-frontend-sa@${PROJECT_ID}.iam.gserviceaccount.com") FILTER USING (TRUE)` — allows the trusted Go BFF to execute parameterized `WHERE user_id = @user_id` queries on behalf of the authenticated caller.
   - Update `scripts/load_test_data.sh` / `scripts/load_test_data.py` to seed fixtures under a dedicated non-human service account identity (`portfolio-copilot-seed-sa@${PROJECT_ID}.iam.gserviceaccount.com`, using its `oauth2ClientId` as `user_id` and its email as `user_email`) with scoped `DELETE` + `WRITE_APPEND` rather than `WRITE_TRUNCATE`.

## Consequences

- **True multi-tenant isolation:** A human user logging in through IAP starts with a clean empty workspace and never sees service-account seeded fixtures or another user's holdings, IPS, W-2s, or transactions across the UI, Firestore, MCP, or BigQuery OneMCP.
- **Demonstrable defense in depth:** Even if a prompt-injected copilot agent requests another `user_id` from `portfolio-copilot-mcp` or runs an unscoped `SELECT *` against BigQuery OneMCP, both layers reject or filter out non-caller records automatically.
- **Clean repository hygiene:** No personal names, emails, or project IDs are hardcoded in `testdata/` or scripts; any user can download generic sample files from GitHub and upload them into their own isolated tenant.
