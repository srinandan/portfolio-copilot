# ADR-0039: Adversarial Logged-In User Hardening, Trade Gate Integrity, and Scoped Headless Reviewer Tokens

## Status

Accepted. Amended by [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md) (out-of-band `X-Reviewer-Scope-Token` header-only delivery, `portfolio-copilot-advisory-mcp` / `portfolio-copilot-spending-mcp` split, and `bigquery.readonly` scoped to spending MCP). Extends [ADR-0035](0035-readonly-mcp-and-oauth-3lo-bindings.md), [ADR-0036](0036-two-agent-a2a-streaming-and-go-hitl-gate.md), and [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md). Tracked in [Issue #409](https://github.com/srinandan/portfolio-copilot/issues/409) (PRs #410, #411, #412, #413).

## Context

[ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md) established per-user IAP identity, 3LO OBO MCP enforcement, and BigQuery Row-Level Access Policies, assuming authenticated callers used the application normally. A red-team review against an **adversarial or compromised logged-in IAP user**, **indirect prompt injection** (via bank CSV transaction descriptions, W-2 PDFs, or external filings/search), and **browser-mediated CSRF** uncovered four classes of exploitable gaps:

1. **Trade execution & IPS rule bypasses:**
   - `frontend/server/a2a.go` unmarshaled `ProposedAction` directly from the Copilot LLM's `hitl_proposal` fence without recomputing `estimated_price_usd` / `estimated_value_usd` from authoritative quotes. Because `RuleConcentrationLimit` trusted `action.EstimatedValueUSD` (defaulting to `$0` when nil) and `HandlePlanResumeA2A` skipped recalculation when `EstimatedPriceUSD` was nil, a prompt-injected Copilot or crafted edit could pass concentration checks on an oversized market order while displaying a tiny estimated value on `ApprovalCard.vue`.
   - `stagePendingProposal` accepted LLM-supplied `action_id` values and used Firestore `Set`, allowing overwrite of existing executed or rejected actions.
   - Independent Reviewer verdicts were streamed to the UI but never persisted or enforced at execution time (`HandlePlanResumeA2A` only re-ran deterministic Go rules, skipped Reviewer re-checks on edits, left Approve clickable on failed verdicts, allowed unowned actions with empty `UserID`, and had a non-transactional read-then-submit window).
   - `RuleAllocationBandDirection` skipped new positions not already in `holdings.Positions`, letting a buy of an unheld US equity ticker bypass an already over-allocated equity band.
2. **Cross-tenant pivots on headless Reviewer MCP, OAuth callback, and A2A sessions:**
   - `portfolio-copilot-mcp` deployed with `ALLOW_HEADLESS_IAM_CALLERS=true` so the headless `portfolio-reviewer-agent` (which has no end-user 3LO OAuth token) could call read-only tools via Cloud Run IAM. Without caller verification or user-id scoping, a prompt injection placed inside `ProposedAction.rationale` by User B could coerce `portfolio-reviewer-agent` to call `get_portfolio_snapshot(user_id="<User A>")` and echo User A's holdings back inside `reviewer_verdict.rule_results[].detail`.
   - `/auth/callback` was mounted outside `IAPIdentityMiddleware`, and `lookupPendingConsent` fell back to matching any pending consent for the same `auth_provider_name` regardless of who initiated it, allowing cross-user consent hijacking or `pc_auth_resume` prompt leakage.
   - `HandlePlanA2A` forwarded arbitrary client-supplied `session_id` values as A2A `contextId` without verifying that the session belonged to `caller.UserID`.
3. **Perimeter, CSRF, and abuse surfaces:**
   - `frontend/cloudbuild.yaml` set `REQUIRE_IAP=true` without setting `IAP_JWT_AUDIENCE`, leaving inbound `X-Goog-IAP-JWT-Assertion` signatures unverified in Go; additionally, `extractCallerFromIAP` still accepted raw `X-Goog-Authenticated-User-*` headers if the JWT header was omitted.
   - `/api/*` mutation routes lacked Fetch Metadata (`Sec-Fetch-Site`), `Origin`, and `Content-Type: application/json` enforcement (Gin's `ShouldBindJSON` parses `text/plain` bodies, permitting CORS simple-request CSRF if IAP cookies are sent cross-site).
   - JSON mutation endpoints and `/api/telemetry/v1/traces` lacked request body caps, span count limits, and CSV row/field length caps. BigQuery OneMCP 3LO requested full `bigquery` scope instead of `bigquery.readonly`.
4. **Exfiltration, privacy, and build hygiene:**
   - Rendered Markdown allowed links to arbitrary external domains (one-click data exfiltration from prompt-injected chat replies), CSP included `script-src 'unsafe-inline'` and wildcard `connect-src https:`, Document AI W-2 parsing logged raw PII fields to Cloud Logging, and `frontend/cloudbuild.yaml` downloaded `jq` without SHA-256 verification.

Poisoned Agent Registry Skills (requiring IAM write access to Agent Registry and per-skill IAM grants) and per-user live brokerage accounts remain outside scope for this reference implementation.

## Decision

### 1. Unbreakable Go Trade Execution & IPS Enforcement Gate (Phase 1, PR #410)

- **Server-side valuation recomputation:** Always replace LLM- or client-supplied `estimated_price_usd` and `estimated_value_usd` with authoritative pricing (`s.Quotes.GetQuote` for market orders, positive `limit_price_usd` for limit orders) in both `stagePendingProposal` and `HandlePlanResumeA2A` (approve and edit). Fail closed on missing or non-positive quotes. `RuleConcentrationLimit` fails closed whenever `estimated_value_usd` is nil or `<= 0`.
- **Server-minted immutable `action_id`:** Unconditionally generate `action.ActionID = uuid.NewString()` in `stagePendingProposal` and persist via Firestore `Create` (`CreateProposedAction`) so existing actions can never be overwritten.
- **Persisted fail-closed Reviewer verdicts & transactional claim:** Persist `review_overall_pass` and `reviewer_verdict_id` on `ProposedAction`. Enforce `action.UserID != "" && action.UserID == validUID` and `review_overall_pass == true` on approve, re-run full review (deterministic rules + independent Reviewer) on edit, atomically transition `pending_approval -> approved` via `ClaimProposedActionForExecution` in a Firestore transaction before calling Alpaca, and disable **Approve Trade** in `ApprovalCard.vue` whenever compliance review fails.
- **Asset-class inference for unheld tickers:** `RuleAllocationBandDirection` infers asset classes for unheld known tickers so buying a different equity ticker cannot bypass an over-allocated equity band.

### 2. Cross-Tenant Isolation & Scoped Headless Reviewer Tokens (Phase 2, PR #411)

- **HMAC-SHA256 scoped headless Reviewer tokens (`REVIEWER_SCOPE_HMAC_KEY`):**
  - Store a shared 256-bit HMAC signing secret `REVIEWER_SCOPE_HMAC_KEY` in Secret Manager (`scripts/setup_secrets.sh`, `scripts/setup_reviewer_bindings.sh`) and mount it **exclusively** on the two trusted Go services (`portfolio-copilot-frontend-sa` and `portfolio-copilot-mcp-sa`). Neither LLM agent ever has access to the key.
  - Before invoking `portfolio-reviewer-agent`, `frontend/server/reviewer.go` mints a short-lived (5-minute) signed `scope_token` (`base64url({"sub":"<user_id>","exp":<unix>}).base64url(HMAC-SHA256)`) bound strictly to the authenticated caller's `user_id` and passes it in the audit prompt.
  - `portfolio-reviewer-agent` (`agents/reviewer.md`) passes `scope_token` on every `portfolio-copilot-mcp` tool call (`pkg/mcpserver/scope_token.go`, accepted via `arguments.scope_token` or `X-Reviewer-Scope-Token`).
  - `portfolio-copilot-mcp` verifies the HMAC signature and expiration, binds `CallerPrincipal{Sub}` in request context, and denies any `user_id` mismatch (`access denied`). Even a prompt-injected Reviewer cannot read another tenant's data or forge a token for another `user_id`.
  - Optionally enforce `ALLOWED_HEADLESS_IAM_SUBJECTS` by validating `X-Serverless-Authorization` OIDC ID tokens so only the Reviewer identity (never the Copilot agent) can invoke MCP headlessly.
- **IAP-bound OAuth 3LO callbacks & consent URL allowlist:** Mount `GET`/`POST /auth/callback` behind `IAPIdentityMiddleware`, bind `pendingConsent` to `InitiatorUserID`, require matching `caller.UserID` on callback and `GET /api/auth/resume` (`OwnerUserID`), and restrict `isSafeConsentUrl` in `DashboardView.vue` to `accounts.google.com` and `agentidentitycredentials.googleapis.com` (plus localhost for dev).
- **User-bound A2A sessions:** Track `session_id -> owner_user_id` in `frontend/server/a2a.go`; return `403 Forbidden` on cross-user reuse and drop unissued client-supplied `session_id` values for authenticated IAP callers.

### 3. Perimeter, CSRF, and Abuse Guardrails (Phase 3, PR #412)

- **Inbound IAP JWT verification:** Resolve `PROJECT_NUMBER` in `frontend/cloudbuild.yaml` to set `IAP_JWT_AUDIENCE=/projects/${PROJECT_NUMBER}/locations/${_REGION}/services/${_SERVICE}`. When `IAP_JWT_AUDIENCE` is non-empty, `extractCallerFromIAP` requires a cryptographically verified `X-Goog-IAP-JWT-Assertion` and ignores raw `X-Goog-Authenticated-User-*` headers alone.
- **Same-origin CSRF & Content-Type enforcement:** Mount `SameOriginMiddleware` (`Sec-Fetch-Site` + `Origin` host match, rejecting `Origin: null`) on `/api/*` and `RequireJSONContentTypeMiddleware` on JSON mutation endpoints to block `text/plain` simple-request bypasses.
- **Abuse & cost caps:** Apply `MaxBodySizeMiddleware` across all JSON mutations (1 MiB API, 256 KiB telemetry), cap browser telemetry batches (`<= 50` spans, bounded names and attributes), cap CSV uploads (`<= 5,000` rows, `<= 256`-char text fields), and narrow BigQuery OneMCP 3LO OAuth scope in `scripts/setup_copilot_bindings.sh` from `bigquery` to `bigquery.readonly`.

### 4. Output/Exfiltration Hygiene, Privacy & Red-Team Suite (Phase 4, PR #413)

- **Markdown link allowlist:** Restrict clickable Markdown links in `frontend/src/services/markdown.ts` to HTTPS URLs on trusted financial reference domains (`sec.gov`, `investor.gov`, `finra.org`, `irs.gov`, `federalreserve.gov`, `github.com`, `finance.yahoo.com`, `alpaca.markets`), rendering non-allowlisted links as inert plain text.
- **Strict CSP:** Remove `'unsafe-inline'` from `script-src`, narrow `connect-src` to `'self'`, and add `base-uri 'self'; form-action 'self'; frame-ancestors 'none'`.
- **W-2 PII log redaction & pinned build tools:** Remove raw extracted W-2 PII fields from Cloud Logging in `pkg/documentai/gcp.go`, pin the official SHA-256 checksum for `jq-1.7.1` in `frontend/cloudbuild.yaml`, and add an end-to-end red-team regression test suite (`frontend/server/security_test.go`).

## Consequences

- **Zero trust in LLM-emitted trade parameters or client hints:** Even a completely prompt-injected Copilot or a malicious authenticated IAP user cannot spoof trade values, overwrite historical actions, bypass Reviewer vetoes, hijack another user's session/OAuth flow, or pivot through the headless Reviewer to read another tenant's portfolio.
- **Operational rollout:** `scripts/setup_secrets.sh` automatically provisions `REVIEWER_SCOPE_HMAC_KEY` (idempotently, without rotating existing secrets) and grants secret-level `roles/secretmanager.secretAccessor` exclusively to `portfolio-copilot-frontend-sa` and `portfolio-copilot-mcp-sa`. Both Cloud Build files mount the secret automatically when present, and `make register-mcp` publishes the `scope_token` parameter to Agent Registry.
- **Tradeoff:** Headless Reviewer calls require both `portfolio-copilot-frontend` and `portfolio-copilot-mcp` to share the same `REVIEWER_SCOPE_HMAC_KEY` secret version; rotating the key requires redeploying both services.
