# ADR-0043: Multi-User Standalone Google Chat 3LO OBO and Telemetry

- **Status:** Accepted
- **Date:** 2026-12-18
- **Related PRs / Issues:** `portfolio-copilot#480`, `srinandan/agent-harness#208`, `srinandan/agent-harness#209`, `srinandan/agent-harness#210`, `srinandan/agent-harness#211`, `srinandan/agent-harness#212`, `srinandan/agent-harness#213`
- **Related ADRs:** Amends [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md) and [ADR-0041](0041-agent-harness-v09-structured-outputs.md). See also [ADR-0011](0011-least-privilege-identities.md), [ADR-0013](0013-authenticated-cloud-run.md), [ADR-0019](0019-distributed-tracing-frontend-and-server.md), [ADR-0034](0034-agent-harness-cloud-run-and-go-core.md), [ADR-0035](0035-readonly-mcp-and-oauth-3lo-bindings.md), and [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md).

## Context

Portfolio Copilot supports an optional Google Chat companion adapter (`portfolio-copilot-gchat`, deployed from the unmodified `agent-harness-gchat` image) that calls `portfolio-copilot-agent` over A2A v1.0.

After moving `portfolio-copilot-gchat` onto its own dedicated service account (`portfolio-copilot-gchat-sa`) in `v0.10.0`, every tool call that required 3LO OAuth was rejected when `GCHAT_ALLOW_SHARED_SA_3LO=false` because the adapter ran under a single shared service account with no per-user assertion path.

Enabling 3LO OAuth in Google Chat had four hard constraints:

1. **True multi-user isolation:** Users must never share the adapter's service account token or see each other's sessions, consents, or financial data.
2. **Standalone operation (no web UI required):** Google Chat must complete OAuth consent even in deployments where `portfolio-copilot-frontend` is not installed.
3. **BFF coexistence:** When `portfolio-copilot-frontend` is also deployed, both callers must coexist against the same `portfolio-copilot-agent` and resolve the same human user to the same canonical `accounts.google.com:<sub>` identity.
4. **Private ingress under organization policies:** `iam.allowedPolicyMemberDomains` forbids granting `allUsers` invoker access on `portfolio-copilot-gchat`.

## Alternatives considered

| Option | Why it was rejected |
|---|---|
| **Single-user mode (`GCHAT_ALLOW_SHARED_SA_3LO=true`)** | Binds every Chat user's 3LO grant to the shared `portfolio-copilot-gchat-sa` identity, violating per-user isolation. |
| **Route Chat 3LO callbacks through `portfolio-copilot-frontend/auth/callback`** | Breaks standalone zero-UI deployments, and the BFF's `pendingAuthStore` only tracks consent nonces initiated by the web UI. |
| **Expose `portfolio-copilot-gchat` publicly (`allUsers`) with its own `/oauth/callback`** | Blocked by `iam.allowedPolicyMemberDomains` org policies and widens the public attack surface of the adapter. |
| **Rely solely on `authorizationEventObject.userIdToken`** | `gcloud beta workspace-add-ons chat-app-config` has no `oauthScopes` field for standalone Chat apps, so Google Chat does not supply `userIdToken` on webhook events. |

## Decision

Adopt `srinandan/agent-harness` `v0.9.10` across `portfolio-copilot-agent`, `portfolio-copilot-reviewer-agent`, and `portfolio-copilot-gchat` (zero forked `agent-harness` Go code):

1. **Per-user `sa_jwt` assertions from `portfolio-copilot-gchat`:**
   - Enable `GCHAT_USER_ASSERTION_MODE=sa_jwt` (with `GCHAT_ALLOW_SHARED_SA_3LO=false` retained). The adapter validates that `event.chat.user.name` matches `users/<digits>` and calls IAM Credentials `signJwt` to mint a short-lived user assertion JWT (cached in a bounded LRU cache, `max_ttl` up to `5m`).
   - `scripts/deploy_gchat.sh` grants resource-level `roles/iam.serviceAccountTokenCreator` to `portfolio-copilot-gchat-sa` **strictly on itself** (never project-level; controlled by `GCHAT_GRANT_SELF_TOKEN_CREATOR=true`).
   - Brain maps `sa_jwt` assertions to the exact same canonical `accounts.google.com:<sub>` subject hash as IAP JWTs forwarded by the web BFF, so per-user 3LO tokens share safely across Google Chat and the web UI without cross-user leakage.

2. **Per-caller assertion rules on `portfolio-copilot-agent`:**
   - Configure `OBO_TRUSTED_ASSERTION_CALLERS` (a JSON array mutually exclusive with the legacy `OBO_TRUSTED_ASSERTION_SUBJECTS` / `OBO_USER_ASSERTION_JWT_AUDIENCE` pair) listing each trusted caller with its own verification mode:
     - `portfolio-copilot-frontend-sa`: `mode: "iap"`, `audience: "/projects/<PROJECT_NUMBER>/locations/<REGION>/services/portfolio-copilot-frontend"` (omit for standalone Chat deployments without a web UI).
     - `portfolio-copilot-gchat-sa`: `mode: "sa_jwt"`, `audience: "<COPILOT_URL>"`, `max_ttl: "5m"`.
   - `scripts/deploy_copilot_agent.sh` validates mutual exclusivity and JSON array syntax before building, skips auto-wiring the legacy pair when `OBO_TRUSTED_ASSERTION_CALLERS` is provided, and renders `deploy/service-copilot.yaml.tmpl` with JSON-quoted YAML 1.2 scalars (leaving `$(SESSION_DIR)` untouched) so quotes and newlines inside the JSON array render safely.

3. **Reuse Brain's IAP-protected `/v1/auth/callback` with callback-only direct access:**
   - Keep `portfolio-copilot-gchat` private (`--no-allow-unauthenticated`). Grant end users `roles/iap.httpsResourceAccessor` on `portfolio-copilot-agent` so their browsers can complete OAuth consent at `https://<copilot-url>/v1/auth/callback`.
   - Allowlist that exact callback URL via `OBO_ALLOWED_CONTINUE_URIS` on Brain and pass it via `GCHAT_AUTH_CONTINUE_URI` on `portfolio-copilot-gchat`.
   - Set `OBO_DIRECT_CALLER_CALLBACK_ONLY=true` on Brain so direct non-delegated callers are blocked (`403 direct_caller_forbidden` on REST, JSON-RPC `-31003` on A2A) from `/a2a`, `/extendedAgentCard`, `/v1/sessions*`, and `/v1/memories*`, while keeping `GET /v1/auth/callback`, `POST /v1/auth/finalize`, `/v1/health`, and the plain public `/.well-known/agent-card.json` reachable.
   - Set `PUBLIC_BASE_URL=https://<copilot-url>` on Brain so HSTS, the `Secure` attribute on the CSRF cookie, and same-origin `Origin` checks remain `https` even when Cloud Run's Envoy proxy forwards `X-Forwarded-Proto: http`.
   - `agent-harness` `v0.9.10` (`#212`) overrides the global `Referrer-Policy: no-referrer` header strictly to `same-origin` on the `200 OK` HTML confirmation page of `GET /v1/auth/callback`, so browsers send the real same-origin `Origin` header instead of `Origin: null` on `POST /v1/auth/finalize` while `normalizeOrigin` keeps rejecting `Origin: null` with `403 cross_origin_denied`.

4. **Preserve custom cross-org IAP OAuth clients:**
   - When end users belong to a different Google Workspace organization than `portfolio-copilot-agent`'s GCP project, attach a custom external OAuth 2.0 Web Client to `portfolio-copilot-agent`'s IAP settings while preserving existing `programmaticClients`.
   - Because `gcloud beta iap settings get` returns only `clientSecretSha256` (never the raw secret), `scripts/deploy_gchat.sh` skips IAP settings writes when the adapter's client ID is already in `programmaticClients`, and uses an IAP REST `PATCH` with `updateMask=accessSettings.oauthSettings.programmaticClients` (via a `0600` `curl -K` auth config file) when appending to a service that has a custom `clientId` / `clientSecretSha256`.

5. **Fail-closed deploy guards and non-interactive probes:**
   - `scripts/deploy_gchat.sh` refuses `GCHAT_USER_ASSERTION_MODE=sa_jwt` paired with `GCHAT_OIDC_VERIFY=cloud_run_iam` unless `GCHAT_ALLOW_SA_JWT_WITH_CLOUD_RUN_IAM=true` is explicitly passed, and refuses `GCHAT_SIMULATOR_SA` alongside `sa_jwt` unless `GCHAT_ALLOW_SIMULATOR_WITH_SA_JWT=true` is passed for isolated testing.
   - All stderr-suppressed `gcloud` probes in `scripts/deploy_gchat.sh` pass `--quiet` so deploys do not hang on interactive prompts (`agent-harness#211`).

6. **OpenTelemetry tracing in `portfolio-copilot-gchat`:**
   - Configure `OTEL_MODE=otlp`, `OTEL_EXPORTER_OTLP_ENDPOINT=https://telemetry.googleapis.com`, `OTEL_SERVICE_NAME`, `GOOGLE_CLOUD_PROJECT`, and `GOOGLE_CLOUD_LOCATION` in `deploy/service-gchat.yaml.tmpl` to propagate W3C `traceparent` headers from Google Chat webhooks through async `gchat.turn` spans into `portfolio-copilot-agent` (`agent-harness#213`).
   - Grant `roles/telemetry.writer`, `roles/logging.logWriter`, and `roles/serviceusage.serviceUsageConsumer` (`--condition=None`) to `portfolio-copilot-gchat-sa` in `scripts/deploy_gchat.sh`, matching both agent services.

## Consequences and trust boundary

- **Governance stays in the Go BFF:** `portfolio-copilot-gchat` handles conversational analysis, drift checks, equity research, and drafted proposals. Human-in-the-loop trade approval, independent Reviewer gating, Firestore writes, and optional Alpaca paper execution remain exclusively inside `portfolio-copilot-frontend`.
- **`cloud_run_iam` invoker boundary:** Under `GCHAT_OIDC_VERIFY=cloud_run_iam`, any principal holding `run.routes.invoke` on `portfolio-copilot-gchat` (including inherited project/folder roles) could forge `event.chat.user.name` and mint `sa_jwt` assertions for any `users/<digits>` account. Keep `roles/run.invoker` declaratively scoped to the Workspace Add-on service agent only, omit `GCHAT_SIMULATOR_SA` on production redeploys (which revokes its binding automatically), and avoid granting project-level `roles/run.invoker` — or switch to `GCHAT_OIDC_VERIFY=strict_oidc` where unauthenticated ingress with in-container OIDC verification is permitted.
- **Deploy-script unit tests:** `scripts/test_deploy_copilot_agent.py` and `scripts/test_deploy_gchat.py` verify guardrails, IAM bindings, `--quiet` probes, custom IAP preservation, and JSON-quoted YAML rendering without calling GCP.
