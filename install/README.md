# Install and Deployment Guide

This guide walks through deploying the five core Cloud Run services (`portfolio-copilot-advisory-mcp`, `portfolio-copilot-spending-mcp`, `portfolio-copilot-agent`, `portfolio-copilot-reviewer-agent`, `portfolio-copilot-frontend`) plus the optional `portfolio-copilot-gchat` adapter, registering skills and MCP tools in Agent Registry, configuring 3LO OAuth with Agent Identity Auth Manager, and running the stack locally.

## Prerequisites

- Authenticated `gcloud` CLI targeting a GCP project inside a Google Cloud Organization (required for Cloud Run SPIFFE Agent Identity).
- Go 1.27.5+ matching `go.mod`.
- Node.js 24+ and `npm` for the Vue 3 SPA.
- Local utilities: `jq`, `envsubst` (`gettext`), and `python3`.
- Base agent runtime images published to Artifact Registry in your project from [`srinandan/agent-harness`](https://github.com/srinandan/agent-harness).
- A passive GEAP ReasoningEngine (`agent-harness-state` or `portfolio-copilot-state`) provisioned in `${REGION}` (the self-contained `portfolio-copilot` Model Armor template is provisioned below by `make setup-all` / `scripts/setup_model_armor.sh`).

> **Cloudtop note:** If you run `gcloud` from a Corp Cloudtop with Certificate Based Access (CBA), direct `curl` calls require an ADC token (`gcloud auth application-default print-access-token`). The deploy scripts fall back to ADC automatically. For `gcloud agent-identity auth-providers create`, export `CLOUDSDK_AUTH_ACCESS_TOKEN=$(gcloud auth application-default print-access-token)` if the default credential returns a CBA denial.

## 1. Base Infrastructure Setup

Provision Secret Manager secrets (an auto-generated 256-bit `REVIEWER_SCOPE_HMAC_KEY` used to cryptographically scope headless Reviewer MCP calls to a single user per [ADR-0039](../docs/adr/0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md)), BigQuery, Firestore, service accounts, the regional Cloud KMS symmetric key (`portfolio-copilot/user-broker-credentials`) used to encrypt optional per-user Alpaca paper API keys per [ADR-0040](../docs/adr/0040-byo-alpaca-paper-keys-and-optional-execution.md), Document AI, Model Armor, and Agent Registry skills:

```bash
export PROJECT_ID="$(gcloud config get-value project)"
export REGION="us-central1"

# Provision base infrastructure (including Cloud KMS key + IAM for frontend-sa and advisory-sa)
# and register all 8 skills in Agent Registry (global)
make setup-all

# Seed canonical Firestore and BigQuery demo fixtures
make load-testdata
```

> **SEC EDGAR & Per-User Alpaca Paper Keys:** `portfolio-copilot-advisory-mcp` uses **SEC EDGAR** (`SEC_EDGAR_USER_AGENT`, required on Cloud Run) for company fundamentals and fails closed instead of falling back to mock data. For live/delayed **Alpaca Market Data** quotes (free Basic IEX tier, 200 req/min) and optional paper trade execution, each user pastes their own Alpaca Paper API key in **Profile -> Brokerage** (`/profile?tab=brokerage`), where the Go BFF verifies it against `paper-api.alpaca.markets/v2/account`, encrypts it with Cloud KMS (bound to `user_id` AAD), and stores the base64 ciphertext in Firestore ([ADR-0040](../docs/adr/0040-byo-alpaca-paper-keys-and-optional-execution.md)). Both `portfolio-copilot-frontend` and `portfolio-copilot-advisory-mcp` reuse the caller's own key so one user's Alpaca quota cannot affect another; `portfolio-copilot-advisory-sa` holds **decrypt-only** `roles/cloudkms.cryptoKeyDecrypter` on that key and never shares credentials across tenants.

## 2. Read-Only MCP Servers

A single dual-mode Go binary (`cmd/mcp-server`) runs as two isolated private Cloud Run services (`--no-allow-unauthenticated`; see [ADR-0042](../docs/adr/0042-domain-scoped-mcp-servers-and-bq-obo.md)):

- `portfolio-copilot-advisory-mcp` (`advisory` mode, 6 tools) runs under `portfolio-copilot-advisory-sa` (`portfolio_copilot_advisory_fs` conditioned on `(default)`, `portfolio_copilot_trace_writer`, `secretAccessor` on `REVIEWER_SCOPE_HMAC_KEY`, and decrypt-only `roles/cloudkms.cryptoKeyDecrypter` on `user-broker-credentials` for per-user Alpaca quotes).
- `portfolio-copilot-spending-mcp` (`spending` mode, 4 tools) runs under `portfolio-copilot-spending-sa` (`portfolio_copilot_bq_job` project-level, `portfolio_copilot_bq_meta` dataset-level, `portfolio_copilot_bq_table_reader` table-level on `checking_transactions`, `portfolio_copilot_trace_writer`; zero Firestore roles, zero `REVIEWER_SCOPE_HMAC_KEY`, zero BigQuery Row Access Policy). It enforces strict 3LO OBO (`bigquery.readonly`) and rejects headless callers.

```bash
# Deploy both private Cloud Run MCP servers with OAuth client-ID pinning and
# SEC EDGAR User-Agent (required for advisory mode; pass SPENDING_OBO_ALLOWED_CLIENT_IDS
# to pin a distinct client for spending mode). Advisory mode auto-discovers
# BROKER_KMS_KEY_NAME when `make setup-kms` has been run.
OBO_ALLOWED_CLIENT_IDS="<OAUTH_CLIENT_ID>" \
  SEC_EDGAR_USER_AGENT="PortfolioCopilot you@example.com" \
  DOCUMENT_AI_PROCESSOR_ID=none make deploy-mcp

# Register both in Agent Registry with explicit --mcp-server-spec-type=tool-spec
# (or individually with make register-advisory-mcp / make register-spending-mcp)
DOCUMENT_AI_PROCESSOR_ID=none make register-mcp
```

## 3. Agent Services

Both agent services build thin images (`deploy/Dockerfile.copilot`, `deploy/Dockerfile.reviewer`) layered on the unmodified base runtime with no hardcoded project IDs:

```bash
# Deploy primary copilot agent (Agent Registry Bindings, USE_STATIC_MCP=false)
DOCUMENT_AI_PROCESSOR_ID=none make deploy-copilot-agent

# Deploy independent read-only reviewer agent (direct Cloud Run IAM to MCP)
DOCUMENT_AI_PROCESSOR_ID=none make deploy-reviewer-agent
```

## 4. Frontend and Go BFF

Deploy `portfolio-copilot-frontend` first so its Cloud Run URL is available for the Auth Manager 3LO continue URI in step 5. `frontend/cloudbuild.yaml` enables Native Cloud Run IAP (`--iap --no-allow-unauthenticated`), configures `REQUIRE_IAP=true` and `IAP_JWT_AUDIENCE`, discovers `AGENT_URL`, `REVIEWER_AGENT_URL`, `AGENT_IAP_AUDIENCE`, `DOCUMENT_AI_PROCESSOR_ID`, and `BROKER_KMS_KEY_NAME` (when provisioned), and mounts `REVIEWER_SCOPE_HMAC_KEY` from Secret Manager:

```bash
SEC_EDGAR_USER_AGENT="PortfolioCopilot you@example.com" make deploy-frontend
```

Grant your user browser access through IAP (if your Google account belongs to a different organization than the GCP project, also configure your OAuth 2.0 Web Client under IAP custom OAuth settings and add `https://iap.googleapis.com/v1/oauth/clientIds/<CLIENT_ID>:handleRedirect` to its Authorized redirect URIs):

```bash
gcloud beta iap web add-iam-policy-binding \
  --project="${PROJECT_ID}" \
  --resource-type=cloud-run \
  --region="${REGION}" \
  --service=portfolio-copilot-frontend \
  --member="user:$(gcloud config get-value account)" \
  --role="roles/iap.httpsResourceAccessor"
```

To redeploy all five services in sequence after initial setup:

```bash
OBO_ALLOWED_CLIENT_IDS="<OAUTH_CLIENT_ID>" \
  SEC_EDGAR_USER_AGENT="PortfolioCopilot you@example.com" \
  DOCUMENT_AI_PROCESSOR_ID=none make deploy
```

> **Upgrading existing deployments:** Run `make setup-kms` (or `make bind-copilot-agent`) **before** redeploying `portfolio-copilot-advisory-mcp` so `portfolio-copilot-advisory-sa` holds `roles/cloudkms.cryptoKeyDecrypter` before receiving `BROKER_KMS_KEY_NAME`. If you use tag-triggered Cloud Build pipelines, update or recreate existing `portfolio-copilot-advisory-mcp-tag` and `portfolio-copilot-frontend-tag` triggers with `_SEC_EDGAR_USER_AGENT` and grant the Cloud Build service account resource-scoped `roles/cloudkms.viewer` (re-running `scripts/setup_cloudbuild_triggers.sh` grants the viewer bindings and skips existing triggers). Enable `cloudkms.googleapis.com` `DATA_READ` Data Access audit logs in GCP to audit every decrypt call.

### User Onboarding (COPILOT_USERS_GROUP)

Set `COPILOT_USERS_GROUP` to a Google Group email to manage user access in one step (see [ADR-0044](../docs/adr/0044-minimal-custom-iam-roles-and-appid-labeling.md)). Once configured, adding or removing a member in that group grants or revokes all four user-level controls:

- BigQuery job creation (`projects/${PROJECT_ID}/roles/portfolio_copilot_bq_job`) via `scripts/setup_iam_roles.sh`.
- Table-level BigQuery read access (`projects/${PROJECT_ID}/roles/portfolio_copilot_bq_table_reader` on `checking_transactions`, paired with the row-access policy) via `scripts/setup_bigquery.sh`.
- Browser access through IAP (`roles/iap.httpsResourceAccessor` on `portfolio-copilot-frontend`) via `scripts/setup_cloudrun.sh`.
- The BigQuery `user_self_access` row-access policy (tightened from `allAuthenticatedUsers` to `group:${COPILOT_USERS_GROUP}`, while preserving `bff_service_account_access`) via `scripts/setup_bigquery.sh`.

Once `user_self_access` is restricted to a group, re-running `scripts/setup_bigquery.sh` (or `make load-testdata`) without `COPILOT_USERS_GROUP` refuses to widen it back to `allAuthenticatedUsers` unless `ALLOW_ALL_AUTHENTICATED_USERS=true` is explicitly set.

Export `COPILOT_USERS_GROUP` (no whitespace, quotes, or backslashes) and run the setup scripts in order so `portfolio-copilot-frontend-sa` exists before updating the BigQuery row-access policy:

```shell
export COPILOT_USERS_GROUP="portfolio-copilot-users@example.com"

./scripts/setup_iam_roles.sh "${PROJECT_ID}"
./scripts/setup_cloudrun.sh "${PROJECT_ID}" "${REGION}"
./scripts/setup_bigquery.sh "${PROJECT_ID}"
```

**Single-user fallback:** Leave `COPILOT_USERS_GROUP` unset when running for a single operator. `scripts/setup_cloudrun.sh` grants `roles/iap.httpsResourceAccessor` to `IAP_USER_ACCOUNT` (defaulting to your active `gcloud` user), and `scripts/setup_bigquery.sh` keeps `user_self_access` scoped to `allAuthenticatedUsers` filtered by `SESSION_USER()`. Grant `projects/${PROJECT_ID}/roles/portfolio_copilot_bq_job` directly to an individual `user:<email>` principal if that account runs `portfolio-copilot-spending-mcp` queries.

## 5. OAuth 3LO and Auth Manager

Configure a single PKCE S256 AuthProvider for delegated per-user OAuth on `portfolio-copilot-agent`:

1. In GCP Console under **Google Auth Platform -> Clients** (or **APIs & Services -> Credentials**), create an **OAuth 2.0 Web Application Client** named `portfolio-copilot-google-3lo`.
2. Add the v1 Auth Manager callback URI to **Authorized redirect URIs**:
   ```text
   https://agentidentitycredentials.googleapis.com/v1/projects/<PROJECT_ID>/locations/<REGION>/authProviders/portfolio-copilot-google-3lo/oauthcallback
   ```
3. Download the client JSON outside the git repository (`chmod 600`) and create the AuthProvider using a temporary `0600` `--flags-file` so the client secret stays out of shell arguments:

```bash
PROVIDER_ID="portfolio-copilot-google-3lo"
FRONTEND_URL="$(gcloud run services describe portfolio-copilot-frontend --project="${PROJECT_ID}" --region="${REGION}" --format='value(status.url)')"

# Grant your admin user roles/agentidentity.admin
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="user:$(gcloud config get-value account)" \
  --role="roles/agentidentity.admin" --condition=None --quiet

OLD_UMASK="$(umask)"; umask 077
FLAGS_FILE="$(mktemp)"
trap 'rm -f "${FLAGS_FILE}"' EXIT
CLIENT_ID="$(python3 - /path/to/client_secret.json "${FLAGS_FILE}" <<'PY'
import json, sys
with open(sys.argv[1]) as f:
    doc = json.load(f)
web = doc.get("web") or doc.get("installed") or doc
with open(sys.argv[2], "w") as out:
    json.dump({"--three-legged-oauth-client-secret": web["client_secret"]}, out)
print(web["client_id"])
PY
)"
umask "${OLD_UMASK}"

CLOUDSDK_AUTH_ACCESS_TOKEN="$(gcloud auth application-default print-access-token)" \
gcloud agent-identity auth-providers create "${PROVIDER_ID}" \
  --project="${PROJECT_ID}" \
  --location="${REGION}" \
  --labels="appid=portfolio-copilot" \
  --description="Google 3LO OAuth 2.0 provider for Portfolio Copilot MCP" \
  --three-legged-oauth-client-id="${CLIENT_ID}" \
  --flags-file="${FLAGS_FILE}" \
  --three-legged-oauth-authorization-url="https://accounts.google.com/o/oauth2/v2/auth" \
  --three-legged-oauth-token-url="https://oauth2.googleapis.com/token" \
  --three-legged-oauth-default-continue-uri="${FRONTEND_URL}/auth/callback" \
  --three-legged-oauth-enable-pkce
rm -f "${FLAGS_FILE}"; trap - EXIT
```

> **Cross-org OAuth note:** If the GCP project belongs to a different organization than the end user's Workspace account, Workspace App Access Control may allow sign-in scopes (`openid`, `userinfo.email`) while blocking `https://www.googleapis.com/auth/bigquery.readonly` with `Error 400: access_not_configured`. In that case, create a second `AuthProvider` (`SPENDING_AUTH_PROVIDER`) backed by an internal OAuth 2.0 Web Client in the user's Workspace organization (or have the Workspace admin trust the existing client), ensure `bigquery.readonly` is listed under **Google Auth Platform -> Data Access**, and pass `SPENDING_OBO_ALLOWED_CLIENT_IDS` when deploying `portfolio-copilot-spending-mcp`.
>
> **Labels note:** The Agent Identity API currently accepts `--update-labels` on `authProviders` without persisting `labels` on `describe`, so `scripts/ensure_labels.sh` (`make audit-labels`) excludes them.

## 6. IAM and Registry Bindings

Run the binding scripts for both agents. They grant the 7 SPIFFE Agent Identity project roles, scoped `roles/aiplatform.agentContextEditor` on the passive GEAP engine, `roles/run.invoker` on `portfolio-copilot-advisory-mcp` and `portfolio-copilot-spending-mcp` (copilot only), Native Cloud Run IAP `programmaticClients` access for `portfolio-copilot-frontend-sa`, Cloud KMS `roles/cloudkms.cryptoKeyEncrypterDecrypter` on `user-broker-credentials` for `portfolio-copilot-frontend-sa` (plus decrypt-only `roles/cloudkms.cryptoKeyDecrypter` for `portfolio-copilot-advisory-sa`), `REVIEWER_SCOPE_HMAC_KEY` secret access on the trusted Go service accounts, and the two Agent Registry MCP bindings using canonical Google OAuth scopes (`openid,https://www.googleapis.com/auth/userinfo.email` for advisory; adding `https://www.googleapis.com/auth/bigquery.readonly` for spending via `SPENDING_AUTH_PROVIDER`, which defaults to `MCP_AUTH_PROVIDER`).

```bash
# Bind both advisory and spending MCP servers (reuses MCP_AUTH_PROVIDER for spending by default)
MCP_AUTH_PROVIDER=portfolio-copilot-google-3lo \
DOCUMENT_AI_PROCESSOR_ID=none \
  make bind-copilot-agent

DOCUMENT_AI_PROCESSOR_ID=none make bind-reviewer-agent
```

## 7. Live Verification

Verify the frontend BFF health endpoint and streaming A2A path:

```bash
FRONTEND_URL="$(gcloud run services describe portfolio-copilot-frontend --project="${PROJECT_ID}" --region="${REGION}" --format='value(status.url)')"
TOKEN="$(gcloud auth print-identity-token)"

curl -fsS -H "Authorization: Bearer ${TOKEN}" "${FRONTEND_URL}/health"

curl -fsS -N -X POST "${FRONTEND_URL}/api/plan" \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"user_id":"demo_user","message":"Analyze my portfolio drift."}'
```

On the first 3LO turn, the UI renders an inline authorization card. After you complete Google sign-in and confirm on `/auth/callback`, the frontend redirects to `/?auth_finalized=1` and automatically resumes your prompt.

## 8. Optional: Google Chat Companion Adapter

`srinandan/agent-harness` `v0.9.1+` ships an optional Google Chat companion adapter (`agent-harness-gchat`) that exposes `portfolio-copilot-agent` in Google Chat over A2A v1.0 without adding Chat dependencies to the agent or BFF containers (see [ADR-0043](../docs/adr/0043-multi-user-standalone-gchat-3lo-obo.md)).

> **Trust-boundary note:** The generic Google Chat adapter speaks directly to `portfolio-copilot-agent` for conversational portfolio analysis, drift checks, equity research, and drafted trade proposals. Human-in-the-loop trade approval, independent Reviewer gating, Firestore writes, and optional Alpaca paper execution remain exclusively inside the trusted Go BFF (`portfolio-copilot-frontend`).
>
> **3LO OAuth note (multi-user standalone & BFF coexistence, `v0.9.10+`):** By default, `GCHAT_ALLOW_SHARED_SA_3LO=false` blocks 3LO OAuth in Chat so users never share `portfolio-copilot-gchat-sa`. To enable per-user 3LO in Google Chat (with or without the web UI):
> 1. Grant end users `roles/iap.httpsResourceAccessor` on `portfolio-copilot-agent` so their browsers can finish OAuth consent at `https://<copilot-url>/v1/auth/callback`. If end users belong to a different Google Workspace org than the agent's GCP project, attach a custom external Web OAuth client to `portfolio-copilot-agent`'s IAP settings while preserving existing `programmaticClients`.
> 2. Redeploy `portfolio-copilot-agent` with `PUBLIC_BASE_URL="${COPILOT_URL}"` (keeps CSRF cookies `Secure` behind Cloud Run's Envoy proxy), `OBO_ALLOWED_CONTINUE_URIS="${COPILOT_URL}/v1/auth/callback"`, `OBO_DIRECT_CALLER_CALLBACK_ONLY=true` (blocks direct human callers from `/a2a`, `/v1/sessions*`, and `/v1/memories*` while leaving `/v1/auth/callback` and `/v1/auth/finalize` reachable), and `OBO_TRUSTED_ASSERTION_CALLERS` listing both `portfolio-copilot-frontend-sa` (`iap`) and `portfolio-copilot-gchat-sa` (`sa_jwt`, `audience="${COPILOT_URL}"`, `max_ttl="5m"`). Omit the frontend entry for standalone Chat without a web UI.
> 3. Ensure `iamcredentials.googleapis.com` is enabled and deploy `portfolio-copilot-gchat` with `GCHAT_USER_ASSERTION_MODE=sa_jwt`, `GCHAT_ALLOW_SA_JWT_WITH_CLOUD_RUN_IAM=true` (when the project has no untrusted `run.routes.invoke` principals), and `GCHAT_AUTH_CONTINUE_URI="${COPILOT_URL}/v1/auth/callback"`. Omit `GCHAT_SIMULATOR_SA` in production.

1. Deploy `portfolio-copilot-gchat` as a private Cloud Run service (`--no-allow-unauthenticated`). By default, the script creates and uses a dedicated least-privilege `portfolio-copilot-gchat-sa@${PROJECT_ID}.iam.gserviceaccount.com` (overridable via `GCHAT_RUNTIME_SA`), grants it telemetry export roles (`roles/telemetry.writer`, `roles/logging.logWriter`, `roles/serviceusage.serviceUsageConsumer`), grants resource-level `roles/iam.serviceAccountTokenCreator` on itself when `GCHAT_USER_ASSERTION_MODE=sa_jwt`, grants `roles/iap.httpsResourceAccessor` plus `programmaticClients` access on `portfolio-copilot-agent` (preserving any custom IAP OAuth client; or `roles/run.invoker` when `IAP_ENABLED=false`), and uses `GCHAT_ASYNC_MODE=card_refresh` so it works cleanly across projects with zero Chat REST API credentials:

```bash
# Same-project or cross-project (set GCHAT_CHAT_PROJECT_ID to the project hosting the Workspace Add-on)
# For multi-user standalone 3LO, also pass:
#   GCHAT_USER_ASSERTION_MODE=sa_jwt \
#   GCHAT_ALLOW_SA_JWT_WITH_CLOUD_RUN_IAM=true \
#   GCHAT_AUTH_CONTINUE_URI="${COPILOT_URL}/v1/auth/callback"
GCHAT_CHAT_PROJECT_ID="${CHAT_PROJECT_ID:-${PROJECT_ID}}" \
DOCUMENT_AI_PROCESSOR_ID=none \
  make deploy-gchat
```

2. Provision the Google Workspace Add-on Chat app (`chat.googleapis.com` and `gsuiteaddons.googleapis.com`, with `/new`, `/help`, and `/status` slash commands) using an interactive user `gcloud` account:

```bash
GCHAT_CHAT_PROJECT_ID="${CHAT_PROJECT_ID:-${PROJECT_ID}}" \
GCHAT_TEST_USERS="$(gcloud config get-value account)" \
DOCUMENT_AI_PROCESSOR_ID=none \
  make configure-gchat
```

Set `GCHAT_MULTIUSER_SPACES=true` before running both targets if you want to add the app to threaded Google Chat Spaces in addition to 1:1 DMs.

## 9. Local Development

```bash
# Install Vue frontend dependencies
make install

# Run full verification (schema sync, go vet, all Go and Vue tests)
DOCUMENT_AI_PROCESSOR_ID=none make check

# Run read-only Go MCP server locally on :8081
make local-mcp

# Run Vue Vite dev server (:5173) and Go BFF server (:8080)
make local-frontend
make local-server
```

Pass `DOCUMENT_AI_PROCESSOR_ID=none` when running `make` locally without GCP credentials so the Makefile skips Document AI processor discovery.
