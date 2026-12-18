# ADR-0040: Optional Per-User BYO Alpaca Paper API Keys with Cloud KMS

## Status

Accepted. Amended by [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md) (`portfolio-copilot-mcp-sa` and `portfolio-reviewer-agent` renamed to `portfolio-copilot-advisory-sa` and `portfolio-copilot-reviewer-agent`), [ADR-0044](0044-minimal-custom-iam-roles-and-appid-labeling.md) (custom IAM roles), and per-user advisory quote reuse (`portfolio-copilot-advisory-sa` receives decrypt-only `roles/cloudkms.cryptoKeyDecrypter` on `user-broker-credentials` and decrypts only the verified caller principal's own `user_broker_credentials/{user_id}` record—bound to `user_id` AAD—to fetch Alpaca market-data quotes under that user's own rate-limit quota; `portfolio-copilot-spending-sa` and both LLM agent service accounts still hold zero KMS access, and trade execution remains strictly inside `portfolio-copilot-frontend`). Extends [ADR-0035](0035-readonly-mcp-and-oauth-3lo-bindings.md), [ADR-0036](0036-two-agent-a2a-streaming-and-go-hitl-gate.md), [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), and [ADR-0039](0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md).

## Context

Previously, `portfolio-copilot-frontend` mounted a single shared pair of Secret Manager secrets (`ALPACA_API_KEY_ID` and `ALPACA_API_SECRET`). Every authenticated IAP user who approved a paper trade executed against the same shared Alpaca paper account, violating per-user isolation on the execution leg.

In addition, Portfolio Copilot's core workflows — portfolio drift analysis, spending analytics, equity research, IPS compliance review, and trade drafting — do not require Alpaca at all. Brokerage connectivity should be purely optional and needed only when a user chooses to execute an approved paper trade.

We also evaluated three alternatives:
1. **Alpaca OAuth 2.0 (3LO):** Requires an approved Alpaca OAuth application, which is not readily available for individual self-hosted deployments.
2. **Alpaca Trading API MCP Server (`alpacahq/alpaca-mcp-server`):** Rejected because (a) it exposes order-placement write tools (`place_order`, `cancel_order`) to the LLM agent, breaking ADR-0035/0036/0039's strict read-only agent and deterministic HITL execution boundary, and (b) its API-key mode uses a single process-wide key pair rather than per-user BYO keys.
3. **Raw AES key in Secret Manager:** Rejected in favor of Cloud KMS so encryption key material never enters the Cloud Run container's environment or process memory, no dynamic or static Alpaca Secret Manager secrets are needed, and Cloud Audit Logs capture every encrypt/decrypt operation.

## Decision

1. **Optional per-user BYO Alpaca Paper API keys:**
   - Remove shared `ALPACA_API_KEY_ID` / `ALPACA_API_SECRET` mounts from `portfolio-copilot-frontend` and stop provisioning dummy Alpaca secrets in `scripts/setup_secrets.sh`. Zero Alpaca credentials are required to deploy or use Portfolio Copilot for analysis, review, or trade drafting.
   - Add `GET /api/broker/alpaca`, `PUT /api/broker/alpaca`, and `DELETE /api/broker/alpaca` on the Go BFF (`frontend/server/broker.go`), scoped strictly to the IAP-authenticated user.
   - Expose an optional **Brokerage** tab in `ProfileView.vue` (`/profile?tab=brokerage`) where users can verify, connect, update, or disconnect their own Alpaca Paper Trading key.
2. **Paper-only verification on save:**
   - `PUT /api/broker/alpaca` verifies submitted credentials against `GET https://paper-api.alpaca.markets/v2/account` (`pkg/alpaca.PaperExecutor.VerifyCredentials`) before encrypting and persisting them. Live trading keys are rejected by the paper endpoint.
   - `GET /api/broker/alpaca` returns only non-sensitive metadata (`connected`, masked `key_hint`, `account_number`, `account_status`, `updated_at`, `encryption_configured`) with `Cache-Control: no-store`. Raw keys and secrets are never returned after save.
3. **Cloud KMS symmetric encryption with `user_id` AAD and base64 Firestore storage:**
   - Provision a regional symmetric Cloud KMS key (`keyRings/portfolio-copilot/cryptoKeys/user-broker-credentials`, `--purpose=encryption`, no rotation schedule needed) during install via `scripts/setup_kms.sh` (invoked by `scripts/setup_all.sh` and `make setup-kms`).
   - Grant `roles/cloudkms.cryptoKeyEncrypterDecrypter` on that key to `portfolio-copilot-frontend-sa`, and decrypt-only `roles/cloudkms.cryptoKeyDecrypter` to `portfolio-copilot-advisory-sa` so advisory MCP tools can fetch Alpaca market-data quotes using each verified caller's own BYO paper key (preserving per-user rate-limit quotas). `portfolio-copilot-spending-sa` and both LLM agent service accounts (`portfolio-copilot-agent`, `portfolio-reviewer-agent`) receive zero Cloud KMS access. Enable `cloudkms.googleapis.com` `DATA_READ` Data Access audit logs (disabled by default in GCP) to audit every decrypt operation.
   - `pkg/brokercrypto/kms.go` (kept outside `pkg/alpaca` so `depguard` continues banning brokerage execution imports from `cmd/mcp-server` and `pkg/mcpserver`) calls the Cloud KMS v1 REST API (`:encrypt` / `:decrypt`) using ADC (`BROKER_KMS_KEY_NAME`), binding `user_id` as `additionalAuthenticatedData` so ciphertext cannot be replayed across tenants, and stores the base64-encoded ciphertext in a dedicated Firestore collection `user_broker_credentials/{user_id}` separated from `user_profiles`.
   - When a user never stores an Alpaca key (or never executes a trade), Cloud KMS is never invoked.
4. **Fail-closed HITL execution with preserved drafts:**
   - `frontend/server/hitl.go` resolves and decrypts the approving user's BYO credentials **before** `ClaimProposedActionForExecution` and executes via `SubmitOrderWithCredentials` (which never falls back to process env vars).
   - If the user has not connected an Alpaca paper key, approval fails closed with guidance linking to `/profile?tab=brokerage`, leaving the drafted trade in `pending_approval` so the user can connect a key and retry (or reject without ever connecting Alpaca).
   - `ApprovalCard.vue` surfaces an inline notice and disables **Approve Trade** when the user has not connected a paper key, while keeping **Edit** and **Reject** available.

## Consequences

- **Strict tenant isolation end-to-end:** Each user's approved paper trades execute strictly in their own Alpaca paper account, and ciphertext is cryptographically bound to `user_id` inside Cloud KMS.
- **No encryption key material in Cloud Run:** `portfolio-copilot-frontend` receives only the non-secret `BROKER_KMS_KEY_NAME` resource path; key material stays inside Cloud KMS.
- **Zero Alpaca dependency for non-execution users:** New deployments and users who only analyze portfolios or review drafted trades never need an Alpaca account, Alpaca secrets, or runtime KMS calls.
- **No prompt-injection trade execution:** Trade execution remains strictly inside `portfolio-copilot-frontend` behind deterministic + Reviewer IPS checks and human approval. Neither LLM agent identity holds KMS access, and `portfolio-copilot-advisory-mcp` rejects headless Reviewer scope tokens and unverified tool `user_id` arguments before decrypting a caller's key for quotes.
- **Accepted advisory-MCP decrypt blast radius:** Because `portfolio-copilot-advisory-sa` holds both `datastore.entities.{get,list}` on `(default)` and decrypt-only `roles/cloudkms.cryptoKeyDecrypter` on `user-broker-credentials`, `user_id` AAD prevents ciphertext-swap attacks under honest code but would not stop a compromised `advisory-mcp` process from decrypting stored paper-trading keys. Mitigated by paper-only verification (no real funds), private Cloud Run (`--no-allow-unauthenticated`), a static distroless nonroot binary, `depguard` execution isolation, and enabling Cloud KMS `DATA_READ` audit logs.
