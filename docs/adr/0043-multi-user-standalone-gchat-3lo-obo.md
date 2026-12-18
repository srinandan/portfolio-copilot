# ADR-0043: Multi-User Standalone Google Chat 3LO OBO and Telemetry

- Status: Accepted
- Date: 2026-12-18
- Related PRs and issues: `portfolio-copilot#480`, `srinandan/agent-harness#208`, `srinandan/agent-harness#209`, `srinandan/agent-harness#210`, `srinandan/agent-harness#211`, `srinandan/agent-harness#212`, `srinandan/agent-harness#213`
- Related ADRs: amends [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md) and [ADR-0041](0041-agent-harness-v09-structured-outputs.md). See also [ADR-0011](0011-least-privilege-identities.md), [ADR-0013](0013-authenticated-cloud-run.md), [ADR-0019](0019-distributed-tracing-frontend-and-server.md), [ADR-0034](0034-agent-harness-cloud-run-and-go-core.md), [ADR-0035](0035-readonly-mcp-and-oauth-3lo-bindings.md), and [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md).

## Problem context and deployment constraints

Portfolio Copilot supports an optional Google Chat companion adapter (`portfolio-copilot-gchat`, deployed from the unmodified `agent-harness-gchat` image) that calls `portfolio-copilot-agent` over A2A v1.0.

After moving `portfolio-copilot-gchat` onto its own dedicated service account (`portfolio-copilot-gchat-sa`) in `v0.10.0`, the adapter blocked tool calls requiring 3LO OAuth when `GCHAT_ALLOW_SHARED_SA_3LO=false` because it had no per-user assertion path.

Enabling 3LO OAuth in Google Chat required meeting four constraints:

1. Per-user isolation: users must not share the adapter's service account token or access each other's sessions, consents, or financial data.
2. Standalone operation: Google Chat must finish OAuth consent even when `portfolio-copilot-frontend` is not installed.
3. BFF coexistence: when `portfolio-copilot-frontend` is installed, both callers must share `portfolio-copilot-agent` and resolve the same user to the same canonical `accounts.google.com:<sub>` identity.
4. Private ingress under organization policies: `iam.allowedPolicyMemberDomains` forbids granting `allUsers` invoker access on `portfolio-copilot-gchat`.

## Alternatives considered for Chat OAuth

| Option | Why we rejected it |
|---|---|
| **Single-user mode (`GCHAT_ALLOW_SHARED_SA_3LO=true`)** | Binds every Chat user's 3LO grant to the shared `portfolio-copilot-gchat-sa` identity, breaking per-user isolation. |
| **Route Chat 3LO callbacks through `portfolio-copilot-frontend/auth/callback`** | Breaks standalone zero-UI deployments, and the BFF's `pendingAuthStore` only tracks consent nonces initiated by the web UI. |
| **Expose `portfolio-copilot-gchat` publicly (`allUsers`) with its own `/oauth/callback`** | Blocked by `iam.allowedPolicyMemberDomains` org policies and widens the public attack surface of the adapter. |
| **Rely solely on `authorizationEventObject.userIdToken`** | `gcloud beta workspace-add-ons chat-app-config` has no `oauthScopes` field for standalone Chat apps, so Google Chat does not send `userIdToken` on webhook events. |

## Adopted architecture on agent-harness v0.9.10

**Portfolio Copilot keeps `portfolio-copilot-gchat` private, mints short-lived `sa_jwt` user assertions via IAM Credentials, and reuses `portfolio-copilot-agent`'s IAP-protected `/v1/auth/callback` endpoint in callback-only mode.**

Adopt `srinandan/agent-harness` `v0.9.10` across `portfolio-copilot-agent`, `portfolio-copilot-reviewer-agent`, and `portfolio-copilot-gchat` without forking `agent-harness` Go code. The rollout spans six changes:

1. Per-user `sa_jwt` assertions from `portfolio-copilot-gchat`: enable `GCHAT_USER_ASSERTION_MODE=sa_jwt` while keeping `GCHAT_ALLOW_SHARED_SA_3LO=false`. The adapter validates that `event.chat.user.name` matches `users/<digits>` and calls IAM Credentials `signJwt` to mint a short-lived user assertion JWT (cached in a bounded LRU cache, `max_ttl` up to `5m`). `scripts/deploy_gchat.sh` grants resource-level `roles/iam.serviceAccountTokenCreator` to `portfolio-copilot-gchat-sa` strictly on itself (controlled by `GCHAT_GRANT_SELF_TOKEN_CREATOR=true`). Brain maps `sa_jwt` assertions to the same canonical `accounts.google.com:<sub>` subject hash as IAP JWTs forwarded by the web BFF, so per-user 3LO tokens share across Chat and the web UI without cross-user leakage.
2. Per-caller assertion rules on `portfolio-copilot-agent`: set `OBO_TRUSTED_ASSERTION_CALLERS` (a JSON array mutually exclusive with the legacy `OBO_TRUSTED_ASSERTION_SUBJECTS` and `OBO_USER_ASSERTION_JWT_AUDIENCE` pair) with `portfolio-copilot-frontend-sa` using mode `iap` (audience set to the frontend IAP audience; omit for standalone Chat) and `portfolio-copilot-gchat-sa` using mode `sa_jwt` (audience set to the copilot URL, `max_ttl` set to `5m`). `scripts/deploy_copilot_agent.sh` validates mutual exclusivity and JSON array syntax before building, skips auto-wiring the legacy pair when `OBO_TRUSTED_ASSERTION_CALLERS` is provided, and renders `deploy/service-copilot.yaml.tmpl` using JSON-quoted YAML 1.2 scalars (leaving `$(SESSION_DIR)` untouched) so quotes and newlines inside the JSON array remain valid.
3. Callback-only IAP access on Brain: grant end users `roles/iap.httpsResourceAccessor` on `portfolio-copilot-agent` so their browsers can complete OAuth consent at `https://<copilot-url>/v1/auth/callback`. Allowlist that exact URL via `OBO_ALLOWED_CONTINUE_URIS` on Brain and pass it via `GCHAT_AUTH_CONTINUE_URI` on `portfolio-copilot-gchat`. Set `OBO_DIRECT_CALLER_CALLBACK_ONLY=true` on Brain so direct non-delegated callers receive `403 direct_caller_forbidden` on REST and JSON-RPC `-31003` on A2A for `/a2a`, `/extendedAgentCard`, `/v1/sessions*`, and `/v1/memories*`, while keeping `GET /v1/auth/callback`, `POST /v1/auth/finalize`, `/v1/health`, and the plain public `/.well-known/agent-card.json` reachable. Set `PUBLIC_BASE_URL=https://<copilot-url>` on Brain so HSTS, the `Secure` attribute on the CSRF cookie, and same-origin `Origin` checks remain `https` even when Cloud Run's Envoy proxy forwards `X-Forwarded-Proto: http`. `agent-harness` `v0.9.10` (`#212`) overrides the global `Referrer-Policy: no-referrer` header strictly to `same-origin` on the `200 OK` HTML confirmation page of `GET /v1/auth/callback`, so browsers send the real same-origin `Origin` header instead of `Origin: null` on `POST /v1/auth/finalize` while `normalizeOrigin` keeps rejecting `Origin: null` with `403 cross_origin_denied`.
4. Custom cross-org IAP OAuth client preservation: when end users belong to a different Google Workspace organization than `portfolio-copilot-agent`'s GCP project, attach a custom external OAuth 2.0 Web Client to `portfolio-copilot-agent`'s IAP settings while keeping existing `programmaticClients`. Because `gcloud beta iap settings get` returns only `clientSecretSha256` (not the raw secret), `scripts/deploy_gchat.sh` skips IAP settings writes when the adapter's client ID is already registered, and calls IAP REST `PATCH` with `updateMask=accessSettings.oauthSettings.programmaticClients` (via a `0600` `curl -K` auth config file) when appending to a service that has a custom `clientId` or `clientSecretSha256`.
5. Fail-closed deploy guards and non-interactive probes: `scripts/deploy_gchat.sh` refuses `GCHAT_USER_ASSERTION_MODE=sa_jwt` paired with `GCHAT_OIDC_VERIFY=cloud_run_iam` unless `GCHAT_ALLOW_SA_JWT_WITH_CLOUD_RUN_IAM=true` is passed, and refuses `GCHAT_SIMULATOR_SA` alongside `sa_jwt` unless `GCHAT_ALLOW_SIMULATOR_WITH_SA_JWT=true` is passed for isolated testing. All stderr-suppressed `gcloud` probes in `scripts/deploy_gchat.sh` pass `--quiet` so deploys do not hang on interactive prompts (`agent-harness#211`).
6. OpenTelemetry tracing in `portfolio-copilot-gchat`: `deploy/service-gchat.yaml.tmpl` sets `OTEL_MODE=otlp`, `OTEL_EXPORTER_OTLP_ENDPOINT=https://telemetry.googleapis.com`, `OTEL_SERVICE_NAME`, `GOOGLE_CLOUD_PROJECT`, and `GOOGLE_CLOUD_LOCATION` to propagate W3C `traceparent` headers from Google Chat webhooks through async `gchat.turn` spans into `portfolio-copilot-agent` (`agent-harness#213`). `scripts/deploy_gchat.sh` grants `roles/telemetry.writer`, `roles/logging.logWriter`, and `roles/serviceusage.serviceUsageConsumer` (`--condition=None`) to `portfolio-copilot-gchat-sa`, matching both agent services.

## Consequences and runtime trust boundary

- Governance stays in the Go BFF: `portfolio-copilot-gchat` handles conversational analysis, drift checks, equity research, and drafted proposals. Human-in-the-loop trade approval, independent Reviewer gating, Firestore writes, and optional Alpaca paper execution remain inside `portfolio-copilot-frontend`.
- Invoker boundary under `cloud_run_iam`: any principal holding `run.routes.invoke` on `portfolio-copilot-gchat` (including inherited project or folder roles) can forge `event.chat.user.name` and mint `sa_jwt` assertions for any `users/<digits>` account. Keep `roles/run.invoker` declaratively scoped to the Workspace Add-on service agent only, omit `GCHAT_SIMULATOR_SA` on production redeploys (revoking its binding automatically), and avoid granting project-level `roles/run.invoker`. Where unauthenticated ingress with in-container OIDC verification is permitted, switch to `GCHAT_OIDC_VERIFY=strict_oidc`.
- Offline deploy tests: `scripts/test_deploy_copilot_agent.py` and `scripts/test_deploy_gchat.py` verify guardrails, IAM bindings, `--quiet` probes, custom IAP preservation, and JSON-quoted YAML rendering without calling GCP.
