# Install & Deployment Guide

This guide covers end-to-end setup of the four Cloud Run services (`portfolio-copilot-mcp`, `portfolio-copilot-agent`, `portfolio-reviewer-agent`, `portfolio-copilot-frontend`), Agent Registry skills/MCP registration, Agent Identity Auth Manager 3LO OAuth, Native Cloud Run IAP, and local development.

---

## Prerequisites

- `gcloud` CLI authenticated against a GCP project under a Google Cloud Organization (required for Cloud Run SPIFFE Agent Identity)
- `go` 1.25+ (matching `go.mod`)
- `node` / `npm` (Node.js 24+, for the Vue 3 SPA)
- `jq`, `envsubst` (`gettext`), `python3` (for seed/Model Armor utility scripts)
- Unmodified `agent-harness` base images published to Artifact Registry in your project (`${REGION}-docker.pkg.dev/${PROJECT_ID}/agent-harness/agent-harness-brain-base:v0.8.2` and `agent-harness-hands:v0.8.2` from [`srinandan/agent-harness`](https://github.com/srinandan/agent-harness))
- A passive GEAP ReasoningEngine (`agent-harness-state` or `portfolio-copilot-state`) and Model Armor template (`agent-harness`) provisioned in `${REGION}` (see `agent-harness/scripts/setup_infra.sh`)

> **Important Cloudtop note:** If you run `gcloud` from a Corp Cloudtop with Certificate Based Access (CBA), direct `curl` calls require an ADC token (`gcloud auth application-default print-access-token`) rather than `gcloud auth print-access-token`. The deploy scripts handle this fallback automatically. For `gcloud agent-identity auth-providers create`, pass `CLOUDSDK_AUTH_ACCESS_TOKEN=$(gcloud auth application-default print-access-token)` if the default gcloud credential hits a CBA/IAM denial.

---

## 1. Core GCP Infrastructure Setup

Provision Secret Manager, BigQuery, Firestore, Cloud Run frontend SA, dedicated read-only MCP SA, Document AI W-2 processor, Model Armor, and Agent Registry skills:

```bash
export PROJECT_ID="$(gcloud config get-value project)"
export REGION="us-central1"

# 1. Provision base infrastructure and register all 8 skills in Agent Registry (global)
make setup-all

# 2. Replace placeholder Alpaca paper-trading secrets
printf '%s' "<your-alpaca-paper-key-id>" | \
  gcloud secrets versions add ALPACA_API_KEY_ID --data-file=- --project="${PROJECT_ID}"
printf '%s' "<your-alpaca-paper-secret>" | \
  gcloud secrets versions add ALPACA_API_SECRET --data-file=- --project="${PROJECT_ID}"

# 3. Seed canonical Firestore + BigQuery demo fixtures
make load-testdata
```

---

## 2. Deploy & Register the Read-Only Go MCP Server (`portfolio-copilot-mcp`)

`portfolio-copilot-mcp` runs under its own dedicated service account (`portfolio-copilot-mcp-sa`, holding only `roles/datastore.viewer` and `roles/cloudtrace.agent`) with `--no-allow-unauthenticated`:

```bash
# Deploy private Cloud Run MCP server
DOCUMENT_AI_PROCESSOR_ID=none make deploy-mcp

# Register in Agent Registry with explicit --mcp-server-spec-type=tool-spec
# (Do NOT use --functional-type=MCP_SERVER, which does not introspect tool schemas)
DOCUMENT_AI_PROCESSOR_ID=none make register-mcp
```

Note: BigQuery OneMCP (`https://bigquery.googleapis.com/mcp`) is already registered in Agent Registry (`location=global`, `displayName="bigquery.googleapis.com"`) and does not need `register-mcp`.

---

## 3. Deploy the Two Cloud Run Agent Services (`agent-harness` v0.8.2)

Both services build thin images (`deploy/Dockerfile.copilot`, `deploy/Dockerfile.reviewer`) layered on unmodified `agent-harness-brain-base:v0.8.2` with zero copied harness Go code and zero hardcoded project IDs:

```bash
# Deploy primary executor agent (pure Agent Registry Bindings, USE_STATIC_MCP=false)
DOCUMENT_AI_PROCESSOR_ID=none make deploy-copilot-agent

# Deploy independent read-only Reviewer/Critic agent (headless Cloud Run IAM to MCP)
DOCUMENT_AI_PROCESSOR_ID=none make deploy-reviewer-agent
```

---

## 4. Configure Google OAuth 2.0 3LO & Agent Identity Auth Manager

To enable per-user 3LO OAuth for `portfolio-copilot-agent` across both `portfolio-copilot-mcp` (dual-header `X-Serverless-Authorization` + `Authorization`) and `bigquery` OneMCP:

1. In **GCP Console -> Google Auth Platform -> Clients** (or **APIs & Services -> Credentials**), create an **OAuth 2.0 Web Application Client** named `portfolio-copilot-google-3lo`.
2. Add the exact **v1 Auth Manager callback redirect URI** to **Authorized redirect URIs**:
   ```
   https://agentidentitycredentials.googleapis.com/v1/projects/<PROJECT_ID>/locations/<REGION>/authProviders/portfolio-copilot-google-3lo/oauthcallback
   ```
3. Download the JSON file locally (outside the git repo, `chmod 600`) and create the PKCE S256 AuthProvider via a `0600` temp `--flags-file` (never pass secrets in argv or commit them to git):

```bash
PROVIDER_ID="portfolio-copilot-google-3lo"
FRONTEND_URL="$(gcloud run services describe portfolio-copilot-frontend --project="${PROJECT_ID}" --region="${REGION}" --format='value(status.url)')"

# Ensure your admin user holds roles/agentidentity.admin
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
  --description="Google 3LO OAuth 2.0 provider for Portfolio Copilot MCP and BigQuery OneMCP" \
  --three-legged-oauth-client-id="${CLIENT_ID}" \
  --flags-file="${FLAGS_FILE}" \
  --three-legged-oauth-authorization-url="https://accounts.google.com/o/oauth2/v2/auth" \
  --three-legged-oauth-token-url="https://oauth2.googleapis.com/token" \
  --three-legged-oauth-default-continue-uri="${FRONTEND_URL}/auth/callback" \
  --three-legged-oauth-enable-pkce
rm -f "${FLAGS_FILE}"; trap - EXIT
```

---

## 5. Wire IAM, Native Cloud Run IAP, and Agent Registry Bindings

Run the binding scripts for both agents. These scripts configure:
- All 7 SPIFFE Agent Identity project roles (`agentregistry.viewer`, `aiplatform.user`, `logging.logWriter`, `mcp.toolUser`, `modelarmor.user`, `serviceusage.serviceUsageConsumer`, `telemetry.writer`)
- `roles/aiplatform.agentContextEditor` scoped directly to the passive GEAP ReasoningEngine (`agent-harness-state`)
- `roles/run.invoker` on `portfolio-copilot-mcp`
- `roles/run.invoker` for the IAP service agent (`service-<PROJECT_NUMBER>@gcp-sa-iap.iam.gserviceaccount.com`)
- `roles/iap.httpsResourceAccessor` + IAP `programmaticClients` registration for `portfolio-copilot-frontend-sa` (and `agent-harness-smoke` if present)
- `roles/secretmanager.secretAccessor` on `ALPACA_API_KEY_ID` and `ALPACA_API_SECRET` for `portfolio-copilot-frontend-sa`
- Agent Registry Bindings `portfolio-copilot-agent-mcp` and `portfolio-copilot-agent-bigquery` using `portfolio-copilot-google-3lo`

```bash
MCP_AUTH_PROVIDER=portfolio-copilot-google-3lo \
BQ_AUTH_PROVIDER=portfolio-copilot-google-3lo \
DOCUMENT_AI_PROCESSOR_ID=none \
  make bind-copilot-agent

DOCUMENT_AI_PROCESSOR_ID=none make bind-reviewer-agent
```

---

## 6. Deploy the Frontend & Go BFF (`portfolio-copilot-frontend`)

`frontend/cloudbuild.yaml` automatically discovers `AGENT_URL`, `REVIEWER_AGENT_URL`, `AGENT_IAP_AUDIENCE` (`portfolio-copilot-frontend-sa`'s `oauth2ClientId`), `DOCUMENT_AI_PROCESSOR_ID`, and mounts Alpaca paper trading secrets from Secret Manager:

```bash
make deploy-frontend
```

To redeploy all four services in sequence:
```bash
make deploy
```

---

## 7. Verify Installation (Live Smoke Test)

Verify the frontend BFF health and A2A v1.0 streaming path (requires `roles/run.invoker` on `portfolio-copilot-frontend`):

```bash
FRONTEND_URL="$(gcloud run services describe portfolio-copilot-frontend --project="${PROJECT_ID}" --region="${REGION}" --format='value(status.url)')"
TOKEN="$(gcloud auth print-identity-token)"

curl -fsS -H "Authorization: Bearer ${TOKEN}" "${FRONTEND_URL}/health"

curl -fsS -N -X POST "${FRONTEND_URL}/api/plan" \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"user_id":"demo_user","message":"Check my portfolio drift using portfolio_copilot_mcp."}'
```

On the first 3LO turn, Auth Manager returns an OAuth 2.0 consent URL (`TASK_STATE_AUTH_REQUIRED`). After completing consent in the browser, subsequent turns invoke `portfolio-copilot-mcp` and BigQuery OneMCP seamlessly.

---

## 8. Local Development & Testing

```bash
# Install Vue frontend dependencies
make install

# Run full lint + test verification (schema sync, go vet, all Go & Vue tests)
DOCUMENT_AI_PROCESSOR_ID=none make check

# Run read-only Go MCP server locally on :8081
make local-mcp

# Run Vue Vite dev server (:5173) and Go BFF server (:8080)
make local-frontend
make local-server
```

*(Pass `DOCUMENT_AI_PROCESSOR_ID=none` when running `make` locally without GCP credentials so the Makefile skips querying Document AI.)*
