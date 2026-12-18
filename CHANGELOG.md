# Changelog

All notable changes to Portfolio Copilot are recorded here.

Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/); this
project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.10.2] - 2026-12-18

### Added
- **Domain-scoped spending MCP server with 3LO OBO BigQuery RLS (#472, ADR-0042):** Added a dedicated, Firestore-free `portfolio-copilot-spending-mcp` Cloud Run service using a dual-mode `cmd/mcp-server` (`MCP_MODE=advisory|spending`) and removed direct BigQuery remote MCP access from `portfolio-copilot-agent`. Implements a two-step validate-then-execute BigQuery flow: `DryRunValidateSQL` (`jobs.insert` with `dryRun: true` as the zero-row `portfolio-copilot-spending-sa`) followed by `jobs.query` with the verified end-user 3LO bearer token (`bigquery.readonly`) and `maximumBytesBilled` / row / timeout caps. Exposes `get_spending_summary`, `get_checking_transactions`, `calculate_spending_metrics`, and `query_spending_sql`, sharing pure aggregation logic (`pkg/finance/spending.go`) with the Go BFF.
- **Minimal custom IAM roles and group onboarding (#473, #476):** Added `scripts/setup_iam_roles.sh` to manage minimal, resource-scoped GA custom roles (`portfolio_copilot_bq_job`, `portfolio_copilot_bq_meta`, `portfolio_copilot_bq_table_reader`, `portfolio_copilot_bq_rw`, `portfolio_copilot_advisory_fs`, `portfolio_copilot_frontend_fs`, and `portfolio_copilot_trace_writer`), stripping superseded predefined roles from the MCP and frontend service accounts and adding optional `COPILOT_USERS_GROUP` support for single-step IAP, BigQuery job-creation, and Row Access Policy onboarding.
- **Multi-user standalone Google Chat 3LO OBO and OpenTelemetry tracing (#480):** Wired `OBO_TRUSTED_ASSERTION_CALLERS`, `OBO_ALLOWED_CONTINUE_URIS`, and `OBO_DIRECT_CALLER_CALLBACK_ONLY` into `deploy/service-copilot.yaml.tmpl` and `scripts/deploy_copilot_agent.sh` (with fail-fast validation and JSON-quoted YAML rendering so BFF `iap` and Chat `sa_jwt` callers coexist). Wired `GCHAT_USER_ASSERTION_*`, `GCHAT_AUTH_CONTINUE_URI`, `GCHAT_ALLOW_SHARED_SA_3LO`, fail-closed `sa_jwt` simulator and `cloud_run_iam` guards, self-granted resource-level `roles/iam.serviceAccountTokenCreator`, and `OTEL_*` / telemetry IAM bindings (`roles/telemetry.writer`, `roles/logging.logWriter`, `roles/serviceusage.serviceUsageConsumer`) into `deploy/service-gchat.yaml.tmpl` and `scripts/deploy_gchat.sh`, with unit tests in `scripts/test_deploy_copilot_agent.py` and `scripts/test_deploy_gchat.py`.
- **Resource label audit and backfill (#471, #479):** Added `scripts/ensure_labels.sh` (`make audit-labels` / `make ensure-labels`) and `scripts/test_ensure_labels.py` to enforce a single `appid=portfolio-copilot` label (plus `component` on Cloud Run services) and remove legacy `app` labels across label-capable GCP resources.

### Changed
- **Agent Harness `v0.9.8` → `v0.9.10` (#465, #477, #480):** Bumped default `HARNESS_TAG` / `_HARNESS_TAG` from `v0.9.7` to `v0.9.10` across `deploy/Dockerfile.copilot`, `deploy/cloudbuild.{copilot,reviewer}.yaml`, and `scripts/deploy_{copilot_agent,reviewer_agent,gchat}.sh`. Passed `GOOGLE_CLOUD_PROJECT_NUMBER` into both agent service templates for registry-authoritative MCP tool specs without eager 3LO consent errors during discovery, and picked up upstream `gchat` multi-user 3LO, `Referrer-Policy: same-origin` on `GET /v1/auth/callback`, `--quiet` probes, and `gchat-adapter` OpenTelemetry tracing.
- **Service renames (#471, #474):** Renamed `portfolio-copilot-mcp` to `portfolio-copilot-advisory-mcp` (6 read-only Firestore/advisory tools) and `portfolio-reviewer-agent` to `portfolio-copilot-reviewer-agent`.
- **Single `appid` label convention (#479):** Removed the legacy `app=portfolio-copilot` label across templates, configs, BigQuery job labels, scripts, and tests in favor of `appid=portfolio-copilot`.
- **Agent Card version:** Updated `agents/copilot-agent-card.json` and `agents/reviewer-agent-card.json` `version` fields to `0.10.2`.

### Fixed
- **Spending MCP SQL gate and BigQuery OBO hardening (#475, #476, #478):** Required `checking_transactions` as the sole referenced table (rejecting logical views, property graphs, `INFORMATION_SCHEMA`, `EXTERNAL_OBJECT_TRANSFORM`, `VECTOR_SEARCH`, `AI.*`/`ML.*`, `WITH RECURSIVE`, `GENERATE_*ARRAY`, `REPEAT`, `CROSS JOIN`, `SYSTEM_TIME`, `APPENDS(`, `CHANGES(`, restricted columns, and wildcards after stripping block comments). Required `rowLevelSecurityApplied == true` on `dryRun` (allowing omitted `totalBytesProcessed` when RLS is active), bound `jobs.getQueryResults` polling with pinned job ID/location and backoff, sanitized BigQuery HTTP errors, rejected unknown fields and non-finite/negative spending metric inputs, validated project IDs and `jobID`, framed transaction rows as untrusted data (stripping control and bidi-override characters and capping payload/cell sizes), and added structured SHA-256-hashed SQL audit logs.
- **Container, Cloud Build, and client-ID pinning (#475, #478):** Required `OBO_ALLOWED_CLIENT_IDS` on Cloud Run in both advisory and spending modes (with `SPENDING_OBO_ALLOWED_CLIENT_IDS` support), tightened `MCP_URL` to `https://`-only in `deploy/Dockerfile.{copilot,reviewer}`, pinned public Dockerfile base images to multi-arch `@sha256:` digests, added `requestedVerifyOption: VERIFIED` in `frontend/cloudbuild.yaml`, and enforced fail-closed spending-mode checks (`--concurrency=10`, `--clear-secrets`) in `deploy/cloudbuild.mcp.yaml`.
- **Script and IAP safety (#475, #476, #480):** Consolidated BigQuery dataset ACL updates onto an ETag-guarded helper (`scripts/lib_gcp.sh`), moved bearer tokens off `curl` command-line arguments into `0600` `-K` config files, refused widening restricted `user_self_access` Row Access Policies without `ALLOW_ALL_AUTHENTICATED_USERS=true`, preserved custom IAP OAuth clients in `scripts/deploy_gchat.sh` (skipping updates when already registered or patching `programmaticClients` with `updateMask`), and passed `--quiet` to stderr-suppressed `gcloud` probes.

## [0.10.1] - 2026-12-16

### Changed
- **Agent Harness `v0.9.7`:** Bumped `HARNESS_TAG` / `_HARNESS_TAG` from `v0.9.6` to `v0.9.7` across `deploy/cloudbuild.{copilot,reviewer}.yaml`, `deploy/Dockerfile.copilot`, and `scripts/deploy_{copilot_agent,reviewer_agent,gchat}.sh`.
- **Agent Card version:** Updated `agents/copilot-agent-card.json` and `agents/reviewer-agent-card.json` `version` fields to `0.10.1`.

### Fixed
- **Alpine BusyBox `tr` validation in agent Dockerfiles:** Replaced `LC_ALL=C tr -d '[:graph:]'` with `LC_ALL=C tr -d '!-~'` in `deploy/Dockerfile.reviewer` and `deploy/Dockerfile.copilot` so clean non-empty `MCP_URL` values build on `alpine:3.21` while still rejecting whitespace, control characters, and non-ASCII bytes. Added an `Agent Docker mcp-config` CI job in `.github/workflows/ci.yml` that builds `--target mcp-config` with a valid URL and verifies whitespace rejection.
- **Model Armor setup script and quota-project header:** Added `--with requests` to the `uv run` invocations in `scripts/setup_model_armor.sh`, and sent `X-Goog-User-Project` from `get_auth_headers(project_id)` in `scripts/model_armor_floor_settings.py` (with unit tests in `scripts/test_model_armor_floor_settings.py`).
- **MCP deploy client-ID forwarding:** Forwarded optional `OBO_ALLOWED_CLIENT_IDS` as `_OBO_ALLOWED_CLIENT_IDS` in `scripts/deploy_mcp.sh` using the `^|^` `gcloud --substitutions` delimiter so comma-separated client ID lists stay intact, and rejected `|` in substitution values.

## [0.10.0] - 2026-12-16

### Added
- **Agent Harness `v0.9.6` & custom A2A v1.0 Agent Card templates (#448, #449):**
  - Added endpoint-agnostic public and extended Agent Card templates under `agents/{copilot,reviewer}{,-extended}-agent-card.json`, wired `HARNESS_AGENT_CARD_FILE` and `HARNESS_EXTENDED_AGENT_CARD_FILE` in `deploy/Dockerfile.{copilot,reviewer}`, `deploy/service-{copilot,reviewer}.yaml.tmpl`, and `scripts/deploy_{copilot,reviewer}_agent.sh`, and documented them in `AGENTS.md`.
  - Bumped `HARNESS_TAG` / `_HARNESS_TAG` from `v0.9.5` to `v0.9.6` across `deploy/cloudbuild.{copilot,reviewer}.yaml`, `deploy/Dockerfile.copilot`, and `scripts/deploy_{copilot_agent,reviewer_agent,gchat}.sh`.
- **IAP `X-User-Assertion` forwarding and per-user agent scope (#452):**
  - Added `FORWARD_USER_ASSERTION` and `WithUserAssertion` in the Go BFF (`frontend/server/`) to forward verified ES256 IAP assertions to `portfolio-copilot-agent` (never to `portfolio-reviewer-agent`) and partition Copilot sessions with `web:<userID>` scopes (paired with `agent-harness` `v0.9.6`).
- **Out-of-band reviewer scope tokens (#455):**
  - Moved the reviewer scope token from JSON-RPC tool arguments into the `X-Reviewer-Scope-Token` HTTP header (forwarded via `agent-harness` `v0.9.6` `forward_headers`), tightened claims (`aud`, `typ`, `action_id`, 3-tool allowlist, 2-minute TTL), and enforced a 32-byte minimum `ReviewerScopeKey` (`pkg/mcpserver/scope_token.go`, `frontend/server/reviewer.go`).

### Changed
- **Test suite reorganization and CI alignment (#459, #460, #461, #462):**
  - Updated `.agent/skills/unit-testing/SKILL.md` (v0.3.0) and `code-coverage/SKILL.md`, aligned `Makefile`, `frontend/Makefile`, and `AGENTS.md` (`-race -cover`, `./frontend/server/...` in `test-go`, conditional `npm ci` in `test-ui`, and `test-scripts`), added the `Python scripts` CI job, tightened `ci.yml` path filters (`pkg/contracts/*` triggers Firestore emulator, `testdata/*` triggers Go, non-test `frontend/*` triggers Docker build), and enforced a full-tree test-filename check (0 legacy sidecar files remaining).
  - Split `frontend/server/{handlers,hitl}_test.go` and `frontend/src/tests/{Onboarding,Views}.test.ts` into domain-aligned suites, dissolved `security_test.go`, `auth_failclosed_test.go`, `m23_m25_security_test.go`, and `pkg/finance/m24_rules_test.go`, removed stdlib JSON round-trip boilerplate in `pkg/contracts` (plus deleted `profile_test.go`, `App.test.ts`, and `StatusPill.test.ts`), added shared `frontend/src/tests/setup.ts`, and fixed masked/weak assertions, `time.Sleep`, and global state leaks.
- **Dev dependency bump (#456):** Bumped `semver` from `7.8.5` to `7.8.6` in `frontend/package-lock.json`.

### Fixed
- **Dedicated Google Chat SA and Model Armor defaults (#451, #453):** Added a dedicated `portfolio-copilot-gchat-sa`, defaulted Model Armor floor settings to `INSPECT_AND_BLOCK`, switched `scripts/deploy_gchat.sh` to declarative `roles/run.invoker` IAM, and consolidated Layer 2 Model Armor provisioning into a single self-contained `portfolio-copilot` template (with `scripts/test_model_armor_*.py` unit tests).
- **MCP `tokeninfo` verification and fail-closed Cloud Run auth (#454):** Switched MCP OBO token verification to `POST https://oauth2.googleapis.com/tokeninfo` with optional `_OBO_ALLOWED_CLIENT_IDS` audience pinning, enforced fail-closed auth startup when `K_SERVICE != ""`, and removed `decodeUnverifiedIAPJWT`.
- **Auth callback CSRF, reconciled finance totals, and reviewer/HITL guards (#457):** Mounted `SameOriginMiddleware()` on `/auth`, switched HTTPS CSRF cookies to `__Host-pc_auth_csrf` (`Path: "/"`), bound CSRF tokens with HMAC-SHA256 to `caller.UserID` + 10-minute expiry, failed closed on `BUY` orders for unclassified asset classes, used `computeReconciledTotals` in `ComputeRequiresHumanApproval` and `Recommend`, failed closed when `RequireIAP && Reviewer == nil`, and added a 15-minute `DefaultPendingActionTTL`.
- **Mock fallbacks, upload bounds, error sanitization, and `consent_url` validation (#458):** Disabled silent mock fallbacks in production/IAP/OBO modes, switched uploaded document IDs to UUIDs, added `maxLength`/`maxItems` to `user-profile.schema.json`, stripped `RawEntities`, truncated Alpaca errors to 1,024 UTF-8 bytes, sanitized upstream client errors and unified missing/wrong-owner action errors to `proposed action not found`, and validated `consent_url` (HTTPS only, no userinfo, no localhost or private/reserved IPs).
- **Security audit bug-fix batch (#450) & Firestore TTL check (#447):** Remediated audit bugs across BFF, finance, store, and scripts (#450), and switched the Firestore TTL check to `gcloud firestore indexes fields describe` (#447).

## [0.9] - 2026-12-15

### Added
- **Optional Google Chat companion adapter (`portfolio-copilot-gchat`, #443):**
  - Added `deploy/service-gchat.yaml.tmpl`, `deploy/chat_app_config.yaml.tmpl`, `scripts/deploy_gchat.sh`, `scripts/configure_gchat_app.sh`, and `make deploy-gchat` / `make configure-gchat` to deploy the unmodified `agent-harness-gchat` companion service speaking A2A v1.0 to `portfolio-copilot-agent`.
  - Documented Google Chat deployment and Workspace Add-on configuration in `install/README.md` and `README.md`.
- **Registry-authoritative MCP tool schema pinning, GEAP TTLs, and isolated Firestore workspace persistence (#444, #445):**
  - Upgraded `portfolio-copilot-agent`, `portfolio-reviewer-agent`, and `portfolio-copilot-gchat` to unmodified `srinandan/agent-harness` `v0.9.5` (picking up ADR-0021 1:1 DM per-thread session isolation, ADR-0022 MCP schema pinning & zero-consent lazy startup, ADR-0025 GEAP session/Memory Bank TTL, ADR-0026 opt-in Firestore text workspace persistence, and Workspace Add-on `appCommandId` decoding).
  - Configured `portfolio-copilot-agent` with fail-closed `MCP_SCHEMA_EMPTY_SPEC_POLICY=deny` and `MCP_SCHEMA_AUDIT_DRIFT=true`, and `portfolio-reviewer-agent` with `MCP_SCHEMA_EMPTY_SPEC_POLICY=fallback_screened`.
  - Wired configurable `SESSION_TTL`, `MEMORY_BANK_TTL`, and `GEAP_SYNC_MEMORY_BANK_TTL` (`1440h` for Copilot; `24h` session / `0s` memory for stateless Reviewer) and Memory Bank `defaultTtl` reconciliation in `scripts/setup_copilot_bindings.sh`.
  - Enabled opt-in Firestore sandbox workspace persistence on `portfolio-copilot-agent` using a dedicated named Firestore database (`agent-workspaces`) isolated via a database-scoped Cloud IAM Condition (`resource.name=='projects/${PROJECT_ID}/databases/${WORKSPACE_FIRESTORE_DATABASE}'`) so BFF portfolio, HITL, and audit state in `(default)` remain strictly read-only for both agents ([ADR-0035](docs/adr/0035-readonly-mcp-and-oauth-3lo-bindings.md)).
  - Added `/v1/health` `startupProbe` and `livenessProbe` to `deploy/service-copilot.yaml.tmpl`, `deploy/service-reviewer.yaml.tmpl`, and `deploy/service-gchat.yaml.tmpl`.

### Changed
- Raised the canonical MCP tool-spec size guard in `scripts/register_mcp.sh` from 10 KB to Agent Registry's 150 KB (`153600` bytes) limit (#445).
- Updated `scripts/setup_firestore.sh` to create the dedicated named workspace Firestore database and enable TTL on `collectionGroups/files/fields/expireAt` when `WORKSPACE_PERSISTENCE_ENABLED=true` (#445).

## [0.8] - 2026-12-13

### Added
- **Agent Harness `v0.9.0` & Draft 2020-12 JSON Schema structured outputs** ([ADR-0041](docs/adr/0041-agent-harness-v09-structured-outputs.md), #440, #441):
  - Upgraded both Cloud Run agent services (`portfolio-copilot-agent` and `portfolio-reviewer-agent`) to unmodified `srinandan/agent-harness` `v0.9.0`.
  - Enabled `HARNESS_OUTPUT_SCHEMA_MODE=optional` on `portfolio-copilot-agent` (`schemas/proposed-action.schema.json`, artifact `hitl_proposal`) so general Q&A streams Markdown while trade drafts emit schema-validated A2A v1.0 `DataPart` artifacts via `emit_structured_output`.
  - Enabled `HARNESS_OUTPUT_SCHEMA_MODE=required` on `portfolio-reviewer-agent` (`schemas/reviewer-verdict.schema.json`, artifact `reviewer_verdict`, up to 2 automatic repair retries, fail-closed `output_schema_violation`).
  - Updated `frontend/server/a2a.go` and `frontend/server/reviewer.go` to decode A2A v1.0 `DataPart` artifacts first (retaining legacy fenced JSON extraction as backwards-compatible fallback) and surface `metadata.error_code`.
- **Optional per-user BYO Alpaca paper API keys encrypted with Cloud KMS** ([ADR-0040](docs/adr/0040-byo-alpaca-paper-keys-and-optional-execution.md), #417, #418):
  - Made brokerage connectivity purely optional (analysis, review, and trade drafting require zero Alpaca setup).
  - Added `/profile?tab=brokerage` and `GET/PUT/DELETE /api/broker/alpaca` verifying user-supplied keys against `paper-api.alpaca.markets/v2/account` (rejecting live keys), encrypting via Cloud KMS AEAD (`user_id` AAD), and storing base64 ciphertext in Firestore `user_broker_credentials/{user_id}` with zero shared brokerage secrets.
- **Adversarial logged-in user security hardening & scoped headless Reviewer tokens** ([ADR-0039](docs/adr/0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md), #409, #410–#413):
  - Hardened HITL integrity with server-minted `action_id`, persisted Reviewer verdict binding, full Reviewer re-check on edits, and atomic `ClaimProposedActionForExecution` (#410).
  - Added short-lived 5-minute HMAC-SHA256 `scope_token` (`REVIEWER_SCOPE_HMAC_KEY`) for headless Reviewer MCP calls, IAP-authenticated `/auth/callback` with user-bound consent nonces, and user-bound A2A sessions (#411).
  - Enforced strict `IAP_JWT_AUDIENCE`, same-origin CSRF middleware, JSON `Content-Type` and body size caps, CSV/telemetry caps, and `bigquery.readonly` OAuth scope (#412).
  - Added strict CSP, Markdown reference-domain link allowlist, W-2 PII log redaction, pinned `jq-1.7.1` SHA-256, and `frontend/server/security_test.go` red-team coverage (#413).
- **`golangci-lint` v2, race tests, and Apache 2.0 `addlicense` CI enforcement (#438, #439):**
  - Added `.golangci.yaml` (`standard`, `bodyclose`, `depguard` isolation rules for `pkg/contracts`, `pkg/finance`, and read-only `pkg/mcpserver`, `gosec`, `misspell`, `noctx`, `gofmt`), wired `golangci/golangci-lint-action@v9` (`v2.16.0`) and `go test -race` into `.github/workflows/ci.yml`, and hardened `frontend/server/spa.go` with `os.OpenRoot`.
  - Applied Apache 2.0 (`Copyright 2026 Google LLC`) headers across the repository via `addlicense v1.2.0` and added a `CI/License headers` workflow job plus `make license-check` / `make license-fix`.

### Changed
- **Infrastructure hygiene & Reviewer token budget (#414, #415):** Added `appid=portfolio-copilot` labels across GCP resources, capped Cloud Run frontend/MCP scaling at `max-instances=1`, removed create-only flags from `register_mcp` updates, and increased `portfolio-reviewer-agent` `MAX_TOKENS_PER_TURN` to `200000` to accommodate `emit_structured_output` tool turns.
- **Lifted Ask Copilot prompt composer (#416):** Positioned the prompt composer directly below suggested inquiries in `DashboardView.vue`.

### Fixed
- **Full-codebase security, design & correctness audit remediations (#420–#431, PRs #432–#437):**
  - Live BYO Alpaca quote lookup (`GetQuoteWithCredentials`) and fail-closed market-order valuation in production (#420, #432).
  - Fail-closed MCP headless auth and Reviewer invocation when `REVIEWER_SCOPE_HMAC_KEY` is missing, plus required secret verification in `deploy/cloudbuild.mcp.yaml` (#421, #433).
  - Transactional `RejectProposedAction` and unconditional `ips_<userID>` assignment + `ips.Validate()` enforcement on IPS upload (#422, #423, #434).
  - Explicit `http.Server` (`ReadHeaderTimeout: 10s`, `IdleTimeout: 120s`) with graceful `SIGTERM` shutdown, `BQRunner.Close()`, validated `BIGQUERY_DATASET` in `QueryUserTransactions`, mirrored `documents/{docID}` cleanup on W-2 deletion, bounded `InMemoryTTLCache` (1024 entries), and sanitized fallback telemetry `logSpan` attributes (#429, #430, #431, #435).
  - Split US/Intl equity canonical buckets, post-trade allocation band breach checks, fail-closed unclassifiable buys, and canonical `buildIPSBandResolver` usage in `buildDriftTrimDraft` (#425, #426, #436).
  - Enforced IAP JWT `iss == "https://cloud.google.com/iap"`, HMAC-SHA256 signed `pc_auth_resume` cookies, user-scoped `localStorage` auth resume, and optimistic HITL status rollback + real HTTP/SSE error surfacing in `DashboardView.vue` (#424, #427, #428, #437).

## [0.7] - 2026-12-12

### Added
- **Copilot-first multi-turn `/` workspace, elevated HITL cards, and `/api/me` identity** ([ADR-0037](docs/adr/0037-copilot-first-chat-workspace-and-iap-identity.md), #400, #401):
  - Redesigned `/` (`DashboardView.vue`) into a centered multi-turn Copilot chat workspace under a slim collapsible `PortfolioSummaryBar.vue`, keeping full holdings/drift tables on `/portfolio`.
  - Upgraded `ApprovalCard.vue` with expanded trade tickets (`Order type`, `Estimated value`), an **Independent Reviewer Verdict** section, and collapsed completed cards with a **Details** toggle.
  - Added read-only `GET /api/me` (`frontend/server/me.go`, `Cache-Control: no-store`) resolving first name from Firestore `UserProfile.FullName` with IAP email fallback.
- **End-to-end IAP per-user tenant isolation, 3LO OBO MCP enforcement, BigQuery RLS, and SA-owned testdata** ([ADR-0038](docs/adr/0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), #402, #403):
  - Enforced Cloud Run IAP identity (`REQUIRE_IAP=true`) across all `/api/*` routes, deriving canonical `user_id` from Google's immutable `sub`, ignoring client-supplied `user_id`, verifying `action.UserID` ownership in `hitl.go`, namespacing IPS uploads (`ips_<user_id>`), and removing demo fallbacks when Firestore is connected.
  - Enforced 3LO OBO `Authorization: Bearer` tokens (`ENFORCE_OBO_AUTH=true`) in `pkg/mcpserver/auth.go` via cached Google OIDC `userinfo`, rejecting cross-tenant `user_id` mismatches.
  - Added `user_email` and Row-Level Access Policies on BigQuery `checking_transactions` and moved seeded fixtures under dedicated zero-privilege `portfolio-copilot-seed-sa`.

### Changed
- **Upgraded `agent-harness` base runtime to `v0.8.4`:** Bumped `HARNESS_TAG` across `deploy/cloudbuild.copilot.yaml`, `deploy/cloudbuild.reviewer.yaml`, `deploy/Dockerfile.copilot`, `scripts/deploy_copilot_agent.sh`, and `scripts/deploy_reviewer_agent.sh` to pick up `SessionMetadataStore` metadata-only GEAP lookups, Model Armor multi-`Content-Encoding`/JSON object key/HTTP `202` screening, MCP header RFC 7230 validation & dial-time SSRF protection, and Go `1.27.5` / `golang.org/x/net v0.64.0`.
- **Removed dead NL-to-SQL and legacy files; upgraded Go toolchain (#406, #407):** Removed unused `PrepareSecureSQL` in favor of fixed `QueryUserTransactions`, removed leftover legacy Python/dashboard files, and bumped Go to `1.27.5` and `golang.org/x/net` to `v0.64.0`.
- **Dedicated GEAP ReasoningEngine preference (#399):** Preferred dedicated `portfolio-copilot` GEAP ReasoningEngine over shared `agent-harness-state` during agent deployment and binding scripts.

### Fixed
- **Asset-class normalization, per-user active IPS superseding, and UI polish (#404, #405):** Normalized asset-class synonyms across finance/store/frontend, superseded active IPS records per user without clobbering unrelated fields on profile saves, and fixed summary ribbon layout, Documents CSV/JSON format labels, and Spending percentages.

## [0.6] - 2026-12-10

### Added
- **Unmodified `agent-harness` (`v0.8.3`) + all-Go backend architecture** ([ADR-0034](docs/adr/0034-agent-harness-cloud-run-and-go-core.md), [ADR-0035](docs/adr/0035-readonly-mcp-and-oauth-3lo-bindings.md), [ADR-0036](docs/adr/0036-two-agent-a2a-streaming-and-go-hitl-gate.md), #380–#398):
  - Replaced the legacy Python ADK / Agent Runtime orchestrator (archived on branch `agent-runtime`, tag `v0.5-agent-runtime-archive`) with `portfolio-copilot-agent` and independent read-only `portfolio-reviewer-agent` layered on `srinandan/agent-harness`, a read-only Go Cloud Run MCP server (`cmd/mcp-server`, `pkg/mcpserver`), and the Go BFF (`frontend/server/`) holding all Firestore writes and Alpaca execution.
  - Enabled Native Cloud Run IAP, CSRF-protected BFF 3LO OAuth callback proxy (`/auth/callback` -> `/v1/auth/finalize`) with `HttpOnly` cookie auto-resume, zero-`v-html` AST Markdown rendering, and per-skill Agent Registry IAM ACLs.

## [0.5] - 2026-11-27

### Added
- **Fiduciary Editorial Desk frontend redesign** ([DESIGN.md](frontend/DESIGN.md), #377):
  - Redesigned the Vue 3 SPA using the Gemini DemoLab `gemini-frontend-design` system
    and documented the updated design tokens, typography, and component specs in
    `frontend/DESIGN.md` and `frontend/README.md`.
  - Adopted a strict 2-font pairing (**Newsreader** for brand wordmark, page titles,
    and hero balances + **Geist** with `tabular-nums` for all UI, prose, tables, and
    financial figures) locked to a 3-size body scale (`13px` / `15px` / `18px`) with
    sentence-case UI labels.
  - Replaced the duplicated raster navbar logo with a bespoke inline SVG shield mark
    and added a toggleable responsive mobile navigation drawer (`<768px`) with
    scroll-aware header separation.
  - Added inline visual target-band tracks to `DriftReportCard`, converted
    `TopHoldingsTable` into a hairline-divided institutional ledger table, wired
    `AssetAllocationCard` to render live holdings dynamically, moved `ProfileView` to
    single-row underline tabs, and added global `@media (prefers-reduced-motion: reduce)`
    support.

### Changed
- **Dependency and toolchain upgrades across Python, Go, and Frontend** (#376):
  - Upgraded `orchestrator` dependencies including `google-adk` (`2.12.0` → `2.15.0`),
    `google-genai` (`2.34.0`), `mcp` (`>=2.3.0,<3`), `fastapi` (`>=0.165.0`),
    `google-cloud-aiplatform` (`>=2.10.0`), `opentelemetry-*`, `pydantic`, `pytest`,
    `ruff`, and `pip>=26.3` in `orchestrator/Dockerfile`.
  - Upgraded Go toolchain to `1.27.4` and updated `cloud.google.com/go/*`,
    `go.opentelemetry.io/otel` (`v1.47.0`), `google.golang.org/grpc` (`v1.85.0`), and
    `golang.org/x/crypto` (`v0.59.0`), removing the obsolete `GO-2026-5932` ignore from
    `osv-scanner.toml`.
  - Upgraded frontend stack to Node.js 24, `vue ^3.5.46`, `vue-router ^5.5.1`,
    `vite ^8.3.8`, `vitest ^5.1.1`, `tailwindcss ^4.3.5`, `typescript ~6.0.3`, and
    `vue-tsc ^3.3.14`, clearing all OSV-Scanner security advisories.

### Fixed
- **ADK `FunctionResultDelta.call_id` crash and reviewer skill cleanup** (#376):
  Added idempotent `patch_adk_function_result_delta()` in
  `orchestrator/src/orchestrator/managed_agents/worker.py` to handle `google-genai >= 2.23.0`
  removing `call_id` from `FunctionResultDelta`, removed local `.py` path references from
  `skills/reviewer/SKILL.md`, and ensured `python3-pip` is installed in the orchestrator
  Cloud Build step.
- **Onboarding header collision and empty-state allocation chart** (#377):
  Hid the global navbar on `/onboarding` so the dedicated onboarding progress header renders
  without overlap, and prevented `PortfolioView` from rendering a partial 5% cash sliver
  before holdings positions load.

## [0.4] - 2026-10-19

### Added
- **Model Armor runtime guardrail plugin** ([ADR-0032](docs/adr/0032-model-armor-runtime-plugin.md), #369):
  Added an in-Runner per-request guardrail plugin (`orchestrator/src/orchestrator/guardrails/model_armor_plugin.py`),
  enabled by default (`MODEL_ARMOR_PLUGIN_ENABLED=true`), that screens user prompts and
  model responses via regional Model Armor templates (`portfolio-copilot-prompt`,
  `portfolio-copilot-response`) backed by Cloud DLP inspect templates for sensitive
  financial PII (`US_SOCIAL_SECURITY_NUMBER`, `CREDIT_CARD_NUMBER`, `US_BANK_ROUTING_MICR`,
  `IBAN_CODE`), complementing project-wide Model Armor Floor Settings.
- **ADK native per-request telemetry** (#369):
  Opted into ADK native per-request OpenTelemetry tracing via `RunConfig`
  (`orchestrator/src/orchestrator/adk_telemetry.py`).
- **Storage identity validation, BOLA protection, and tenant cache isolation** ([ADR-0031](docs/adr/0031-storage-identity-and-cache-isolation.md), #353, #354):
  Added strict caller identity validation across Firestore and BigQuery data paths and
  isolated in-memory caches by user identity.

### Changed
- **Dependency and platform upgrades** (#369, #370, #371, #372, #373, #374):
  - Upgraded `orchestrator` Python dependencies including `google-adk` (`2.12.0`),
    `google-cloud-aiplatform` (`1.148.0`), `google-genai` (`1.73.1`), `fastapi` (`0.136.0`),
    `mcp` (`1.27.0`), `pydantic` (`2.13.2`), and `uvicorn` (`0.44.0`).
  - Upgraded Go toolchain to `1.26.9` and updated `google.golang.org/grpc` (`v1.83.2`),
    `go.opentelemetry.io/otel` (`v1.45.0`), and `cloud.google.com/go/*` libraries,
    resolving all Dependabot and OSV-Scanner security advisories.
  - Upgraded `frontend` toolchain and dependencies to Node.js 22, Vite 8 (`^8.3.4`),
    Vitest 5 (`^5.0.5`), Vue 3.5 (`^3.5.44`), Vue Router 5 (`^5.4.0`), Pinia 4 (`^4.1.0`),
    and Tailwind CSS 4 (`^4.3.3` with `@tailwindcss/postcss`).

### Fixed
- **IPS constraint integrity floor across Python and Go** ([ADR-0030](docs/adr/0030-ips-constraint-integrity-floor.md), #355, #360):
  Enforced non-bypassable policy constraint floors in both Python and Go contracts,
  including gating the document upload path against out-of-bounds IPS configurations.
- **BigQuery SQL scoping and MCP parameter encoding** ([ADR-0029](docs/adr/0029-bigquery-sql-scoping-and-hardening.md), [ADR-0033](docs/adr/0033-bigquery-mcp-parameter-encoding.md), #369):
  Hardened CTE row-scoping for natural-language SQL queries and safely encoded query
  parameters on the BigQuery Remote MCP path.
- **XML delimiter isolation for untrusted inputs** ([ADR-0028](docs/adr/0028-xml-delimiter-prompt-hardening.md)):
  Wrapped untrusted user and data inputs in escaped XML delimiters before prompt construction.
- **OpenTelemetry ASGI context detach suppression** (#358):
  Suppressed harmless cross-context token detach `ValueError` exceptions in streaming ASGI middleware.
- **Frontend Content Security Policy (CSP)** (#357):
  Allowed Google Fonts (`fonts.googleapis.com`, `fonts.gstatic.com`) in CSP headers so UI
  typography and icons render properly.

## [0.3] - 2026-08-23

### Added
- **Advisory equity research & suitability analysis** ([ADR-0028](docs/adr/0028-equity-research-and-suitability-advisory-analysis.md), #345):
  - Added SEC EDGAR XBRL fundamentals data provider (`sec_edgar.py`) and market quote
    integration (`market_data.py`) with TTL caching (`fundamentals_cache.py`).
  - Added `equity-research` and `suitability` runtime skills for standalone DCF valuation,
    quality metric assessment, and multi-factor portfolio suitability evaluation (`buy` /
    `add` / `hold` / `trim` / `avoid`) against active IPS target bands and risk tolerance.
  - Added synchronous `POST /api/analysis/equity` endpoint and Portfolio view
    `<EquityAnalyzer />` / `<EquityRecommendationCard />` UI components.
- **Form W-2 income statement ingestion via Google Cloud Document AI** ([ADR-0026](docs/adr/0026-w2-document-ai-ingestion-and-profile-sync.md), #340, #342, #343):
  Automated US Form W-2 Document AI processor provisioning (`scripts/setup_documentai.sh`,
  `scripts/setup_processor.go`), in-memory SSN masking (`***-**-XXXX`), Firestore persistence
  (`w2_documents/{w2_id}`), and 1-click annual income synchronization in the Profile & Policy Hub.
- **OTLP trace forwarding for the Go server and browser spans** ([ADR-0019](docs/adr/0019-distributed-tracing-frontend-and-server.md), #313, #336):
  The frontend server's span exporter is now selectable: OTLP (`otlptracehttp`)
  when an OTLP endpoint is configured (`OTEL_EXPORTER_OTLP_ENDPOINT`,
  `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, or `OTEL_TRACES_EXPORTER=otlp`), otherwise
  the native Cloud Trace exporter (unchanged default). Browser spans posted by the
  SPA are now **re-emitted as real spans** — preserving the SPA-supplied
  trace/span/parent ids so the server request span attaches to a real parent —
  instead of only correlating via trace-linked logs; the log path remains as the
  fallback when span export is disabled.
- **Build optimization & developer tooling** (#346):
  Enabled Docker layer caching (`--cache-from`) in Cloud Build for both orchestrator and
  frontend, and added pre-push linter verification targets (`make check`, `make lint`).

## [0.2.0] - 2026-08-18

### Added
- Intent-driven skill planning ([ADR-0022](docs/adr/0022-intent-driven-skill-planning.md)).
  The orchestrator now constructs each plan through a Retrieve → Plan → Resolve →
  Schedule pipeline instead of running all authorized skills in three fixed
  phases: self-describing skill manifests (`manifest.json`) declare each skill's
  `requires`/`produces`, a deterministic resolver + scheduler derives the
  execution layers from that dependency graph, manifests are sourced from the
  Agent Registry at runtime, and an in-process policy (structured predicates +
  a keyword intent classifier) selects which skills run — recall-biased, with an
  exclude-proof default floor. Adds a `PLAN_CONSTRUCTED` audit event and a UI
  plan pre-render (the stepper shows the planned stages up front).
- Remote MCP integration for BigQuery and Firestore ([ADR-0023](docs/adr/0023-firestore-mcp-orchestrator.md)):
  The orchestrator now interacts with Firestore and BigQuery via remote Model Context
  Protocol (MCP) servers with dynamic tool discovery via the Agent Registry.
- Google Cloud Model Armor security configuration:
  Configured Model Armor floor settings to enforce safety guardrails across MCP tool calls.

### Changed
- Generalized checking transaction data models: replaced legacy bank-specific naming with generic account transaction schemas.
- Container image hardening: updated orchestrator container with multi-stage build optimizations and security updates.

### Fixed
- Stitch the orchestrator back into the browser → Go trace across the Vertex `:streamQuery`
  proxy hop. Vertex terminates the gateway's call and re-issues its own request to the
  container, dropping the injected `traceparent` header — so the orchestrator parented its
  work under an unexported Vertex span (a "Missing span ID" root, in a separate Trace ID).
  The gateway now also injects the W3C context into the `:streamQuery` request **body**
  (`plan.go` → `trace_context`), and the orchestrator roots its `:streamQuery`/`:query`
  handlers from that body context (`server.py`; those routes excluded from header-based
  ingress). Direct (`ORCHESTRATOR_URL`) mode keeps normal header ingress on `/v1/*`.
- Give reused-provider orchestrator spans a `service.name`. When Agent Runtime has already
  installed a `TracerProvider`, `_configure_span_export` reuses it (so ADK GenAI spans keep
  exporting) and attaches the Cloud Trace exporter — but that provider's resource carries the
  OTel default `service.name=unknown_service`, so exported spans (`POST /api/stream_reasoning_engine`,
  `invoke_workflow`, `invoke_node`, …) showed **no service name**. `_ensure_service_name` now
  merges `OTEL_SERVICE_NAME` into the reused provider's resource before any span is emitted, so
  request-time FastAPI/ADK tracers inherit it. A real name set upstream is preserved.
- Stop the orchestrator from going silently dark in Cloud Trace. `_configure_span_export`
  disables *all* span export (server spans and ADK/GenAI client spans) when no project is
  resolvable, and `_resolve_project_id` previously only checked env vars — so a container
  missing `PROJECT_ID` / `OTEL_EXPORTER_GCP_TRACE_PROJECT_ID` emitted no traces at all. It
  now falls back to the project from Application Default Credentials (the Agent Identity a
  container always runs as), and the disabled-export path logs at WARNING (was INFO) with
  the env var to set. Propagation was always active; this restores emission.
- Trace the Firestore Remote MCP hop from the orchestrator. Firestore access now
  goes through the remote MCP server (#309), an outbound `httpx` call the
  orchestrator never instrumented — so it emitted no CLIENT span (invisible in
  Cloud Trace) and injected no W3C `traceparent` (the Firestore MCP server started
  a fresh, uncorrelated trace). `server.py` now instruments outbound httpx
  (`opentelemetry-instrumentation-httpx` → `HTTPXClientInstrumentor`), the Python
  analogue of the Go server's `otelhttp` transport (ADR-0019 §1), so the MCP call
  gets a client span and continues the browser → Go → orchestrator trace. Gated by
  the existing `OTEL_TRACES_ENABLED`; never fatal.
- Normalized landing page Net Worth typography and UI consistency in frontend.

## [0.1.0] - 2026-08-14

### Added

**Orchestrator (Python, ADK on Agent Platform Agent Runtime)**
- Registry-driven dynamic planner: at each planning turn, queries the Google
  Cloud Agent Registry for authorized skills and composes a plan from what it
  finds — no hardcoded skill roster (ADR-0004).
- Six runtime skills registered with the Agent Registry:
  `goals-onboarding`, `spending-analysis`, `portfolio-analysis`, `research`,
  `action-drafting`, `reviewer`.
- Managed Agents dispatch: each skill turn is executed by the worker
  Managed Agent with skill-scoped tools and typed output schemas (ADR-0014).
- Deterministic primitives kept in-process (drift, draft-action, spending
  aggregation) — orchestrator pre-computes then hands to the MA (ADR-0016).
- Human-in-the-loop approval gate with approve / edit / reject decisions,
  `MAX_EDIT_ROUNDS` safety cap, and full audit emission on every branch.
- Execution gate placing paper orders against Alpaca with idempotent
  `client_order_id = action_id`; live endpoint never touched.
- Reviewer defense-in-depth: LLM verdict is advisory, orchestrator's
  deterministic re-check is authoritative, and divergence between them is
  captured in the `REVIEW_COMPLETED` audit `detail` field (ADR-0014).
- Live skill revocation detection: planner compares each cycle's authorized
  skills against the previous cycle and emits `SKILL_REVOKED` audit for any
  that disappeared.
- Spending report persistence: orchestrator persists synthesized `SpendingReport` to Firestore collection `spending_reports/{user_id}` upon spending analysis completion (Issue #291).
- HTTP surface for Agent Runtime custom-container deployment (`/livez`,
  `/readyz`, `POST /v1/invoke`, `POST /v1/resume`, `POST /api/reasoning_engine`,
  `POST /api/stream_reasoning_engine`) built around the same `root_agent`
  workflow that runs in tests.
- OpenTelemetry and Cloud Trace emission on Agent Runtime: injects telemetry environment variables (`GOOGLE_CLOUD_AGENT_ENGINE_ENABLE_TELEMETRY`, `OTEL_SEMCONV_STABILITY_OPT_IN`, `OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT`) and grants `roles/cloudtrace.agent` to Agent Identity (#280).
- FastAPI ingress tracing (companion to ADR-0019): `server.py` instruments the
  HTTP ingress (`opentelemetry-instrumentation-fastapi`) so the inbound W3C
  `traceparent` from the frontend gateway is extracted and the orchestrator's
  ADK/GenAI spans continue the same trace instead of starting a fresh one —
  completing a single Trace ID from browser → Go server → orchestrator. Opt-out
  via `OTEL_TRACES_ENABLED=false`; never fatal. (The `#280` env vars enable the
  GenAI/client spans; this adds the server-side context extraction that was
  missing.)
- Orchestrator span export to Cloud Trace: `server.py` configures a Cloud Trace
  exporter (`opentelemetry-exporter-gcp-trace`) with a `service.name` resource
  (`portfolio-copilot-orchestrator`, `OTEL_SERVICE_NAME`) so its server and
  ADK/GenAI spans are actually emitted. Extraction alone (previous item) does not
  export; nothing in-process had wired an exporter, so the orchestrator emitted
  no traces while the frontend did. Attaches to an existing TracerProvider if one
  is present, else installs its own; skips when no project is resolvable. IAM
  (`roles/cloudtrace.agent`) already granted to the Agent Identity in #280.
- Explicit Agent Runtime framework configuration: sets `agent_framework="google-adk"` across container and placeholder deployment paths (#279).
- Structured onboarding endpoint `POST /v1/onboarding/apply` that persists a
  wizard-collected `GoalsOnboardingResult` directly via
  `write_ips_from_interview_result` — same writer + audit path as the LLM
  interview flow.
- Startup verification of SKILL.md metadata and required secrets, wired into
  the FastAPI `lifespan`.
- Session + Memory Bank via Agent Platform services when `AGENT_ENGINE_ID` is
  set; in-memory fallback for tests.

**Contracts and data**
- Tri-representation contracts (Pydantic + Go structs + JSON Schema) for
  `InvestmentPolicyStatement`, `HoldingsSnapshot`, `LiabilitiesSnapshot`,
  `ProposedAction`, `ReviewerVerdict`, `AuditLogEntry`, `GoalsOnboardingResult`,
  and reports, kept in sync by `scripts/sync-schemas.sh` (CI-checked).
- IPS versioning invariant enforced transactionally on both Python
  (`FirestoreClient.update_ips`) and Go (`store.Client.UpdateIPS`).
- Full governance audit log with 13 event types: `SKILL_INVOKED`,
  `SKILL_INVOCATION_FAILED`, `SKILL_REVOKED`, `IPS_CREATED`, `IPS_SUPERSEDED`,
  `ACTION_PROPOSED`, `REVIEW_COMPLETED`, `APPROVAL_REQUESTED`,
  `APPROVAL_GRANTED`, `APPROVAL_REJECTED`, `ACTION_EXECUTED`, `ACTION_FAILED`,
  `REVIEWER_BYPASSED`. Every entry carries actor identity, skill version,
  registry revision ID, and approval scope.
- BigQuery checking transactions sandbox: whitelist requires `SELECT` start,
  rejects `MERGE`/`EXPORT`/`LOAD`/`CALL`/`EXECUTE`/multi-statement scripts,
  wraps every query in a CTE that scopes `checking_transactions` to the caller's
  `user_id`, and strips any qualified prefix so the CTE always shadows.
- Streaming progress events (ADR-0018): the planner reports each pipeline
  stage (discovery, per-skill, approval, execution) as advisory
  `{"kind":"progress"}` SSE frames, interleaved with the ADK event stream via a
  context-variable channel (`progress.py`, `server._interleave_progress`), so
  the UI can show live progress during the 2-4 minute analysis. Advisory only —
  never gates execution; the Firestore audit log stays authoritative.

**Frontend (Vue 3 + TypeScript SPA + Go host)**
- Single Cloud Run service serving compiled SPA + `/api/*` in-process
  (ADR-0017) — no cross-service token minting.
- Six-view SPA: Dashboard, Portfolio, Spending, Documents, Profile,
  Onboarding.
- Unified Profile & Policy hub (`/profile`): 5-tab settings layout (Personal & Family, Goals & Timeline, Risk Calibration & Allocation, Liabilities & Debt, Policy Guardrails) that synchronizes demographic attributes (`user_profiles/{user_id}`) and policy configurations (`ips/{ips_id}_v{version}` and `liabilities/{user_id}`) with atomic versioning (Issue #303, ADR-0021).
- Typed document ingestion (`/documents`): `POST /api/documents` streaming bank transactions CSV to BigQuery (with 1-minute deduplication) and snapshot JSONs to Firestore with IDOR protection (ADR-0020).
- 7-step onboarding wizard with prefill support from active IPS and direct navigation to the unified Profile & Policy hub.
- Dashboard SSE stream wired to `/api/plan` and `/api/plan/resume`:
  extracts HITL approval requests from the ADK event envelope, renders the
  `<ApprovalCard />`, and drives approve / reject / edit through the
  orchestrator's resume path.
- Live analysis progress stepper (`<AnalysisProgress />`, ADR-0018): routes
  `{"kind":"progress"}` SSE frames into a stage checklist
  (running → done / skipped / failed) with an elapsed timer, then clears and
  replaces it with the final output / approval card when the run completes.
- Empty-state on Dashboard with example prompts before any turn has run.
- Structured logging middleware with GCP-compatible `severity` field and
  `X-Cloud-Trace-Context` propagation.
- End-to-end distributed tracing (ADR-0019): a single W3C `traceparent` flows
  browser → Go server → orchestrator. The Go server runs the OpenTelemetry SDK
  with a Cloud Trace exporter (`otelgin` server spans, `otelhttp` propagation to
  the orchestrator, `pkg/store`/`pkg/bigquery` child spans, `roles/cloudtrace.agent`
  on the frontend SA). The SPA generates client/user-action spans and injects
  `traceparent` on every API/SSE call via a dependency-free tracer
  (`services/tracing.ts`), batching spans to `POST /api/telemetry/v1/traces`,
  which records them as trace-correlated logs. Propagation stays on even when
  export is disabled; telemetry never breaks a request.

**Deployment and infrastructure**
- Tag-triggered Cloud Build releases via Developer Connect: pushing a
  `v*` tag builds and deploys orchestrator (Agent Runtime) + frontend
  (Cloud Run) in parallel.
- Root and per-service Makefiles (`make deploy`, `make deploy-orchestrator`,
  `make deploy-frontend`) with deployment rules mandated in `AGENTS.md`.
- Setup scripts under `scripts/` for Secret Manager, BigQuery, Firestore,
  Cloud Run, Managed Agent, Agent Runtime, and skill registration; each
  runs standalone and is composed by `setup_all.sh`.
- Least-privilege per-service SAs (frontend, worker, orchestrator agent
  identity) — no default compute SA usage.
- Agent Runtime explicit framework: deploy script (`scripts/deploy_agent_engine.py`) sets `agent_framework="google-adk"` during Reasoning Engine creation and updates (Issue #279).
- Secret Manager resolution for `ALPACA_API_KEY_ID`, `ALPACA_API_SECRET`,
  and `MANAGED_AGENT_ID` with strict-mode failure at startup in production.

**Testing and CI**
- Canonical drift report fixture (`testdata/drift_report.json`) validated against `schemas/drift-report.schema.json` and seeded into Firestore by `scripts/load_test_data.py` (Issue #293).
- Canonical spending report fixture (`testdata/spending_report.json`) validated against `schemas/spending-report.schema.json` and seeded into Firestore by `scripts/load_test_data.py` (Issue #291).
- Canonical user profile fixture (`testdata/user_profile.json`) validated against `schemas/user-profile.schema.json` and seeded into Firestore by `scripts/load_test_data.py` (Issue #298).
- Upgraded `nanoid` to `>= 3.3.18` to resolve vulnerability GHSA-2v37-7h3g-55p8 (Issue #295).
- ~295 Python tests + 66 Vue tests + Go tests across `pkg/{contracts,store,bigquery}`
  and `frontend/server`.
- CI: Python (uv + pytest with coverage + ruff), Go (build + vet + test with
  Firestore emulator + schema-sync check), Frontend (typecheck + build + vitest
  with coverage + Docker build smoke test).
- CodeQL scanning for Go, JavaScript/TypeScript, and Python (currently
  runs without uploading — see Known Limitations below).
- Skill evaluations via ADK evalset with optional Gemini LLM judge.
- Adversarial evals for the reviewer (prompt injection catch-rate benchmark).
- Nightly live-revocation demo workflow.

**Documentation**
- Spec-driven design under `docs/spec/` (overview, functional, architecture,
  contracts).
- 19 ADRs under `docs/adr/` covering key architectural decisions.
- Per-component READMEs (orchestrator, frontend, install, skills).
- `AGENTS.md` for coding-agent contributors, distinguishing runtime skills
  (`/skills`) from engineering-practice skills (`/.agent/skills`).

### Removed

- Removed unused `/security` view (`SecurityView.vue`), its route, and navbar links (Issue #297).

### Fixed (second-pass review, PR #253)

- `memory_interaction` node no longer writes a hardcoded "user prefers low-risk
  investments" claim into the Memory Bank on every planning turn.
- Frontend HITL approval flow wired end-to-end — approvals now actually
  reach the orchestrator and drive execution rather than mutating client-only
  state.
- Removed REST `/api/proposed_actions/:id/{approve,reject}` endpoints that
  bypassed the HITL gate + audit chain.
- Firestore non-`NotFound` errors return `502 Bad Gateway` instead of demo
  data with `200 OK`.
- BigQuery SQL sandbox switched from a bypassable keyword blocklist
  (missed `MERGE`, `EXPORT DATA`, `EXECUTE IMMEDIATE`, multi-statement
  scripts) to a strict `SELECT`-only whitelist with CTE scoping that
  shadows even fully-qualified table references.
- Orchestrator startup verifications moved from module-import time to
  FastAPI `lifespan` so imports (including test collection) have no side
  effects.
- Reviewer `excluded_sector` rule fails-closed when the IPS defines
  excluded sectors and the ticker's sector cannot be classified.
- `REVIEWER_BYPASSED` audit event emitted whenever
  `PORTFOLIO_COPILOT_ADMIN_BYPASS_REVIEWER=true` skips the reviewer, so
  the escape hatch leaves a ledger trace.
- Onboarding wizard persists collected data directly through the same
  writer the LLM path uses; on failure the UI surfaces the real error
  instead of showing false success.
- Documents view replaced with an honest "coming soon" placeholder (the
  previous version fabricated a `records_parsed: 15` result for any file
  uploaded, with no backend at all).
- Dashboard opens on an empty state with example prompts instead of a
  hardcoded fake AAPL rebalance proposal.
- Frontend `IPSConstraints.account_type` aligned to backend union
  (`'taxable' | 'retirement'`).
- Removed dead `/api/auth-check` (leaked `project_id` metadata) and
  `/api/stream` (5-tick demo) scaffolds and the wildcard CORS middleware
  they lived alongside.
- Removed unused Go Agent Registry client that had drifted to `v1` while
  Python remained on `v1alpha`.
- Frontend `ProposedAction` enum casing normalized to match backend
  serialization; missing status variants (`pending_approval`,
  `reviewed_pass`, `reviewed_fail`) added.

### Deferred to a later release

- **Frontend enum union** still accepts both cases for status/type/side —
  target: normalize on ingest and drop the uppercase variants.
- **Drafting-side sector fail-closed** to mirror the reviewer fix, so
  unclassified-sector tickers never get into the draft in the first place.
- **Structured planner results**: `results.append(...)` still uses an
  f-string with the payload flattened; a structured `{skill, result}` dict
  is cleaner but requires updating ~6 test assertions.
- **Reviewer fallback verdict**: the "IPS/holdings missing" branch of
  `_postprocess_reviewer` currently synthesizes a verdict with empty
  `rule_results`; would be cleaner to raise so `SKILL_INVOCATION_FAILED`
  fires.
- **`secret_loader` test-mode branches**: brittle `Mock`-shape detection
  in production code; targeted cleanup.
- **CodeQL upload**: workflow runs but discards findings
  (`upload: false`); either enable uploads or drop the README badge.

### Known limitations

- Single-user by design (`docs/spec/00-overview.md`) — no multi-tenant
  isolation, no per-user auth boundary beyond Cloud Run IAM.
- Alpaca **paper** trading only; the live endpoint is never wired.
- Reviewer's sector classifier is an 11-ticker hardcoded map; anything
  outside it is classified `Unknown` (reviewer now fails-closed on this
  when the IPS excludes sectors).
- No `CHANGELOG` before this file; earlier history lives in the git log.
- No single source of truth for the project version string yet — a couple
  of `"0.1.0"` literals live in `server.py` and `frontend/package.json`.

---

For pre-release history, see `git log --oneline`.
